package markdown

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// htmlContent converts the HTML of a block into blocks: the paragraphs,
// headings, links and images a README header is made of. It reports false
// when the HTML holds an element it does not convert. The layout, such as
// alignment and image sizes, is lost.
func (c *converter) htmlContent(raw string, line int) ([]document.Block, bool) {
	nodes, err := html.ParseFragment(strings.NewReader(raw), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	if err != nil {
		// NOCOV: the parser reads a string and recovers from any markup.
		return nil, false
	}

	w := &htmlWalker{c: c, line: line, ok: true}

	for _, n := range nodes {
		w.node(n, nil)
	}

	w.flush()

	if w.ok && w.elements {
		c.addLoss(LossHTMLLayout, line)
	}

	return w.blocks, w.ok
}

// htmlWalker collects the blocks of an HTML fragment.
type htmlWalker struct {
	// c is the converter the blocks are for.
	c *converter

	// line is the source line of the HTML block.
	line int

	// blocks holds the blocks made so far.
	blocks []document.Block

	// runs holds the inline content of the paragraph being made.
	runs []run

	// checked is how many of runs lineBreak has looked at.
	checked int

	// ok is false once an element that is not converted was met.
	ok bool

	// elements indicates that an element was met.
	elements bool
}

// node converts n and the nodes below it with marks applied.
func (w *htmlWalker) node(n *html.Node, marks []document.Mark) {
	switch n.Type {
	case html.TextNode:
		if text := strings.Join(strings.Fields(n.Data), " "); text != "" {
			if first, _ := utf8.DecodeRuneInString(n.Data); unicode.IsSpace(first) {
				text = " " + text
			}

			if last, _ := utf8.DecodeLastRuneInString(n.Data); unicode.IsSpace(last) {
				text += " "
			}

			w.runs = append(w.runs, run{text: text, marks: marks})
		} else if n.Data != "" {
			w.runs = append(w.runs, run{text: " ", marks: marks})
		}

		return
	case html.CommentNode:
		w.c.addLoss(LossHTMLComment, w.line)

		return
	case html.ElementNode:
		w.elements = true
	default:
		// NOCOV: a fragment holds no document or doctype node.
		return
	}

	switch n.DataAtom {
	case atom.P, atom.Div, atom.Center, atom.Picture:
		w.flush()
		w.children(n, marks)
		w.flush()
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		w.flush()
		w.heading(n)
	case atom.Ul, atom.Ol:
		w.flush()
		w.list(n)
	case atom.Hr:
		w.flush()
		w.blocks = append(w.blocks, newBlock(document.BlockNodeHorizontalRule, nil, nil))
	case atom.Br:
		w.lineBreak()
	case atom.Img:
		w.image(n, marks)
	case atom.A:
		w.link(n, marks)
	case atom.B, atom.Strong:
		w.children(n, withMark(marks, document.Mark{Type: _markBold}))
	case atom.I, atom.Em:
		w.children(n, withMark(marks, document.Mark{Type: _markItalic}))
	case atom.S, atom.Del, atom.Strike:
		w.children(n, withMark(marks, document.Mark{Type: _markStrike}))
	case atom.Code, atom.Kbd:
		w.code(n, marks)
	case atom.Span, atom.Small, atom.Sub, atom.Sup, atom.Font, atom.U, atom.Source:
		w.children(n, marks)
	default:
		w.ok = false
	}
}

// children converts the nodes below n.
func (w *htmlWalker) children(n *html.Node, marks []document.Mark) {
	for child := n.FirstChild; child != nil; child = child.NextSibling {
		w.node(child, marks)
	}
}

// list converts a list. Each item holds one paragraph and the lists
// under it, as an item of the editor does. A list with no items shows
// nothing, so it is dropped.
func (w *htmlWalker) list(n *html.Node) {
	var items []document.Block

	for li := n.FirstChild; li != nil; li = li.NextSibling {
		switch {
		case li.Type == html.TextNode && strings.TrimSpace(li.Data) == "":
		case li.Type == html.CommentNode:
			w.node(li, nil)
		case li.DataAtom == atom.Li:
			items = append(items, w.item(li))
		default:
			w.ok = false
		}
	}

	if len(items) == 0 {
		return
	}

	if n.DataAtom == atom.Ol {
		w.blocks = append(w.blocks, newBlock(document.BlockNodeOrderedList, document.Attributes{document.AttrStart: 1}, items))

		return
	}

	w.blocks = append(w.blocks, newBlock(document.BlockNodeBulletList, nil, items))
}

// item converts a list item. One that holds more than a paragraph and
// lists does not convert.
func (w *htmlWalker) item(li *html.Node) document.Block {
	sub := &htmlWalker{c: w.c, line: w.line, ok: true}
	sub.children(li, nil)
	sub.flush()

	content := startWithParagraph(sub.blocks)
	if slices.ContainsFunc(content[1:], func(b document.Block) bool { return !slices.Contains(_listTypes, b.Type) }) {
		w.ok = false
	}

	w.ok = w.ok && sub.ok

	return newBlock(document.BlockNodeListItem, nil, content)
}

// lineBreak breaks the line. HTML stacks breaks for spacing, so a break
// right after another, or at the start of a paragraph, is dropped. Each
// run is looked at once, since a line of empty runs and breaks would
// otherwise take quadratic time.
func (w *htmlWalker) lineBreak() {
	unchecked := w.runs[w.checked:]
	w.checked = len(w.runs)

	for _, r := range slices.Backward(unchecked) {
		if r.image != nil || strings.TrimSpace(r.text) != "" {
			w.runs = append(w.runs, run{hard: true})
			w.checked = len(w.runs)

			return
		}

		if r.hard {
			return
		}
	}
}

// flush ends the paragraph being made.
func (w *htmlWalker) flush() {
	w.resolveCodeMarks()

	w.blocks = append(w.blocks, w.c.paragraphs(w.runs)...)
	w.runs, w.checked = nil, 0
}

// resolveCodeMarks leaves no code mark beside another mark, since the
// editor refuses that. A link or an image inside code drops the code
// mark, and any other mark inside code gives way to it.
func (w *htmlWalker) resolveCodeMarks() {
	var inLink, marked bool

	for i := range w.runs {
		r := &w.runs[i]
		if !hasMark(r.marks, _markCode) || (len(r.marks) == 1 && r.image == nil) {
			continue
		}

		if r.image != nil || hasMark(r.marks, _markLink) {
			inLink = inLink || r.image == nil
			r.marks = slices.DeleteFunc(slices.Clone(r.marks), func(m document.Mark) bool { return m.Type == _markCode })

			continue
		}

		r.marks, marked = []document.Mark{{Type: _markCode}}, true
	}

	if inLink {
		w.c.addLoss(LossCodeInLink, w.line)
	}

	if marked {
		w.c.addLoss(LossCodeWithMark, w.line)
	}
}

// heading converts a heading. Its images come first, as image blocks, and
// its text becomes the heading, which keeps no formatting.
func (w *htmlWalker) heading(n *html.Node) {
	w.children(n, nil)

	var (
		images []run
		sb     strings.Builder
	)

	formatted := false

	for _, r := range w.runs {
		switch {
		case r.image != nil:
			images = append(images, r)
		case r.hard:
			sb.WriteString(" ")
		default:
			sb.WriteString(r.text)
			formatted = formatted || len(r.marks) > 0
		}
	}

	w.runs, w.checked = nil, 0
	w.blocks = append(w.blocks, w.c.paragraphs(images)...)

	text := strings.Join(strings.Fields(sb.String()), " ")
	if text == "" {
		return
	}

	if formatted {
		w.c.addLoss(LossHeadingFormatting, w.line)
	}

	level := int(n.Data[1] - '0')
	if level > _maxHeadingLevel {
		w.c.addLoss(LossHeadingLevel, w.line)
		w.blocks = append(w.blocks, newBoldParagraph(text))

		return
	}

	w.blocks = append(w.blocks, newBlock(document.BlockNodeHeading, document.Attributes{document.AttrLevel: level}, newTextContent(text, nil)))
}

// image adds an image. One with an unsafe scheme keeps its alternative
// text only.
func (w *htmlWalker) image(n *html.Node, marks []document.Mark) {
	src, alt := attribute(n, "src"), attribute(n, "alt")
	if src == "" || document.IsUnsafeLinkScheme(document.LinkScheme(src)) {
		if src != "" {
			w.c.addLoss(LossUnsafeLink, w.line)
		}

		w.runs = append(w.runs, run{text: alt, marks: marks})

		return
	}

	w.runs = append(w.runs, run{marks: marks, image: &image{
		src:    src,
		alt:    alt,
		title:  attribute(n, "title"),
		linked: hasMark(marks, _markLink),
		line:   w.line,
	}})
}

// link converts a link. One with an unsafe scheme or no target keeps its
// content only.
func (w *htmlWalker) link(n *html.Node, marks []document.Mark) {
	href := attribute(n, "href")
	if href == "" || document.IsUnsafeLinkScheme(document.LinkScheme(href)) {
		if href != "" {
			w.c.addLoss(LossUnsafeLink, w.line)
		}

		w.children(n, marks)

		return
	}

	w.children(n, withMark(marks, newLinkMark(href, attribute(n, "title"), false)))
}

// code converts inline code. The code mark shares text with no other
// mark, so it gives way to a link around it and wins over the rest. The
// marks inside it are resolved when the paragraph is flushed.
func (w *htmlWalker) code(n *html.Node, marks []document.Mark) {
	switch {
	case hasMark(marks, _markLink):
		w.c.addLoss(LossCodeInLink, w.line)

		w.children(n, marks)

		return
	case len(marks) > 0:
		w.c.addLoss(LossCodeWithMark, w.line)
	}

	w.children(n, []document.Mark{{Type: _markCode}})
}

// attribute returns the value of n's attribute called key, or "".
func attribute(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}

	return ""
}
