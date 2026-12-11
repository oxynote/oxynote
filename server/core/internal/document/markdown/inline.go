package markdown

import (
	"bytes"
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

// _strongLevel is the emphasis level that makes text bold.
const _strongLevel = 2

var (
	// _brTag matches an inline <br> tag.
	_brTag = regexp.MustCompile(`(?i)^<br\s*/?>$`)

	// _tagName captures the element name of an inline HTML tag.
	_tagName = regexp.MustCompile(`^</?([A-Za-z][A-Za-z0-9-]*)`)

	// _htmlElements lists the HTML element names. An inline tag with
	// another name, such as Promise<T> or a JSX component, is text.
	_htmlElements = func() map[string]struct{} {
		names := map[string]struct{}{}

		for n := range strings.FieldsSeq(`a abbr address area article aside audio b bdi bdo blockquote
			br button canvas caption center cite code col colgroup data dd del details dfn dialog div dl
			dt em embed fieldset figcaption figure font footer form h1 h2 h3 h4 h5 h6 header hr i iframe
			img input ins kbd label legend li main map mark meter nav noscript object ol optgroup option
			output p picture pre progress q rp rt ruby s samp script section select small source span
			strike strong style sub summary sup svg table tbody td template textarea tfoot th thead time
			tr track tt u ul var video wbr`) {
			names[n] = struct{}{}
		}

		return names
	}()
)

// run is one piece of a block's inline content: text, a line break, or
// an image the enclosing block places.
type run struct {
	// text is the run's text.
	text string

	// marks are the marks on the run's text.
	marks []document.Mark

	// image is the image the run stands for, if any.
	image *image

	// soft indicates a soft line break, which reads as a space.
	soft bool

	// hard indicates a hard line break, which starts a new paragraph.
	hard bool
}

// image is an image met in inline content.
type image struct {
	// src is the image's target as written.
	src string

	// alt is the image's alternative text.
	alt string

	// title is the image's title.
	title string

	// wikilink indicates that src is a file name, not a path.
	wikilink bool

	// linked indicates that the image sits inside a link.
	linked bool

	// line is the 1-based source line of the image.
	line int
}

// remote reports whether the image is on another site. The editor shows
// only the images stored with a page.
func (img *image) remote() bool {
	return document.LinkScheme(img.src) != "" || strings.HasPrefix(img.src, "//")
}

// inlines returns the inline content of n with marks applied to it.
func (c *converter) inlines(n ast.Node, marks []document.Mark) []run {
	var runs []run

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		converted := c.inline(child, marks)

		// a tag dropped between two spaces leaves only one of them.
		if len(converted) == 0 && len(runs) > 0 {
			last := &runs[len(runs)-1]

			if next, ok := child.NextSibling().(*ast.Text); ok && strings.HasSuffix(last.text, " ") && bytes.HasPrefix(next.Segment.Value(c.src), []byte(" ")) {
				last.text = strings.TrimSuffix(last.text, " ")
			}
		}

		runs = append(runs, converted...)
	}

	return runs
}

// inline converts one inline node with marks applied to it.
func (c *converter) inline(n ast.Node, marks []document.Mark) []run {
	switch n := n.(type) {
	case *ast.Text:
		return c.text(n, marks)
	case *ast.Emphasis:
		mark := _markItalic
		if n.Level >= _strongLevel {
			mark = _markBold
		}

		return c.inlines(n, withMark(marks, document.Mark{Type: mark}))
	case *east.Strikethrough:
		return c.inlines(n, withMark(marks, document.Mark{Type: _markStrike}))
	case *ast.CodeSpan:
		return []run{c.codeSpan(n, marks)}
	case *ast.Link:
		return c.link(n, marks)
	case *ast.AutoLink:
		return []run{c.autoLink(n, marks)}
	case *ast.Image:
		return []run{c.image(n, marks)}
	case *ast.RawHTML:
		return c.rawHTML(n, marks)
	case *wikilink:
		return []run{c.wikilink(n, marks)}
	case *east.FootnoteLink:
		c.addLoss(LossFootnote, c.line(n.Parent()))

		return []run{{text: "[" + strconv.Itoa(n.Index) + "]", marks: marks}}
	case *shortcode:
		return c.shortcode(n, marks)
	case *inlineComment:
		if n.mdx != "" && !c.mdx {
			return []run{{text: strings.ReplaceAll(n.mdx, "\n", " "), marks: marks}}
		}

		c.addLoss(LossComment, c.line(n))

		return nil
	case *inlineHighlight:
		c.addHighlightLoss(n)

		return []run{{text: n.span, marks: marks}}
	case *east.TaskCheckBox, *east.FootnoteBacklink:
		return nil
	default:
		// NOCOV: every inline node the parser makes has a case.
		return c.inlines(n, marks)
	}
}

// text converts a text node, and the line break that ends it.
func (c *converter) text(n *ast.Text, marks []document.Mark) []run {
	runs := []run{{text: unescape(n.Segment.Value(c.src)), marks: marks}}

	switch {
	case n.HardLineBreak():
		runs = append(runs, run{hard: true})
	case n.SoftLineBreak():
		runs = append(runs, run{soft: true, marks: marks})
	}

	return runs
}

// link converts a link. A link with an unsafe scheme keeps its text only.
func (c *converter) link(n *ast.Link, marks []document.Mark) []run {
	href := unescape(n.Destination)
	if document.IsUnsafeLinkScheme(document.LinkScheme(href)) {
		c.addLoss(LossUnsafeLink, c.line(n))

		return c.inlines(n, marks)
	}

	return c.inlines(n, withMark(marks, newLinkMark(href, unescape(n.Title), false)))
}

// autoLink converts a bare URL or email address into a link to it.
func (c *converter) autoLink(n *ast.AutoLink, marks []document.Mark) run {
	label := string(n.Label(c.src))

	url := string(n.URL(c.src))
	if n.AutoLinkType == ast.AutoLinkEmail {
		url = "mailto:" + url
	}

	if document.IsUnsafeLinkScheme(document.LinkScheme(url)) {
		c.addLoss(LossUnsafeLink, c.line(n))

		return run{text: label, marks: marks}
	}

	return run{text: label, marks: withMark(marks, newLinkMark(url, "", false))}
}

// image returns the run of an image for the enclosing block to place. An
// image with an unsafe scheme keeps its alternative text only.
func (c *converter) image(n *ast.Image, marks []document.Mark) run {
	src, alt := unescape(n.Destination), plainText(n, c.src)
	if document.IsUnsafeLinkScheme(document.LinkScheme(src)) {
		c.addLoss(LossUnsafeLink, c.line(n))

		return run{text: alt, marks: marks}
	}

	return run{marks: marks, image: &image{
		src:    src,
		alt:    alt,
		title:  unescape(n.Title),
		linked: hasMark(marks, _markLink),
		line:   c.line(n),
	}}
}

// wikilink converts a wikilink into a link to the page it names. An embed
// of an image becomes the image, and a target with an unsafe scheme keeps
// its text only.
func (c *converter) wikilink(n *wikilink, marks []document.Mark) run {
	if document.IsUnsafeLinkScheme(document.LinkScheme(n.target)) {
		c.addLoss(LossUnsafeLink, c.line(n))

		return run{text: n.text(), marks: marks}
	}

	if n.embed && n.isImage() {
		return run{marks: marks, image: &image{
			src:      n.target,
			alt:      n.label,
			wikilink: true,
			linked:   hasMark(marks, _markLink),
			line:     c.line(n),
		}}
	}

	return run{text: n.text(), marks: withMark(marks, newLinkMark(n.target, "", true))}
}

// codeSpan converts a code span. The code mark shares text with no other
// mark, so it gives way to a link and wins over the rest.
func (c *converter) codeSpan(n *ast.CodeSpan, marks []document.Mark) run {
	code := codeSpanValue(n, c.src)

	switch {
	case hasMark(marks, _markLink):
		c.addLoss(LossCodeInLink, c.line(n))

		return run{text: code, marks: marks}
	case len(marks) > 0:
		c.addLoss(LossCodeWithMark, c.line(n))
	}

	return run{text: code, marks: []document.Mark{{Type: _markCode}}}
}

// rawHTML converts an inline HTML tag: <br> breaks the line, comments and
// HTML element tags are dropped, and anything else stays text.
func (c *converter) rawHTML(n *ast.RawHTML, marks []document.Mark) []run {
	var sb strings.Builder

	for i := range n.Segments.Len() {
		seg := n.Segments.At(i)
		sb.Write(seg.Value(c.src))
	}

	tag := strings.TrimSpace(sb.String())
	line := c.line(n)

	if _brTag.MatchString(tag) {
		return []run{{hard: true}}
	}

	if strings.HasPrefix(tag, "<!--") {
		c.addLoss(LossHTMLComment, line)

		return nil
	}

	m := _tagName.FindStringSubmatch(tag)
	if m == nil {
		return []run{{text: tag, marks: marks}}
	}

	closing := strings.HasPrefix(tag, "</")

	// a component's closing tag ends a component that sits on one line.
	// In MDX, every component tag is markup.
	if unicode.IsUpper(rune(m[1][0])) && (c.mdx || closing) {
		if !closing {
			c.addLoss(LossComponent, line)
		}

		return nil
	}

	if _, ok := _htmlElements[strings.ToLower(m[1])]; !ok {
		return []run{{text: tag, marks: marks}}
	}

	// the closing tag of a pair adds no second loss.
	if !closing {
		c.addLoss(LossInlineHTML, line)
	}

	return nil
}

// paragraphs converts a paragraph's inline content. Each hard line break
// starts a new paragraph.
func (c *converter) paragraphs(runs []run) []document.Block {
	var blocks []document.Block

	start := 0

	for i, r := range runs {
		if !r.hard {
			continue
		}

		// an empty line between two breaks is a blank line the author
		// wanted, as <br><br> makes.
		line := c.paragraphLine(runs[start:i])
		if line == nil && start > 0 {
			line = []document.Block{newBlock(document.BlockNodeParagraph, nil, nil)}
		}

		blocks = append(blocks, line...)
		start = i + 1
	}

	return append(blocks, c.paragraphLine(runs[start:])...)
}

// paragraphLine converts runs that hold no hard line break. A line of
// only images of the import becomes image blocks.
func (c *converter) paragraphLine(runs []run) []document.Block {
	var images []*image

	for _, r := range runs {
		switch {
		case r.image != nil && !r.image.remote():
			images = append(images, r.image)
		case r.image == nil && (r.soft || strings.TrimSpace(r.text) == ""):
		default:
			return []document.Block{newBlock(document.BlockNodeParagraph, nil, c.textNodes(runs))}
		}
	}

	if len(images) == 0 {
		return nil
	}

	blocks := make([]document.Block, 0, len(images))

	for _, img := range images {
		if img.linked {
			c.addLoss(LossImageInLink, img.line)
		}

		blocks = append(blocks, newImageBlock(img))
	}

	return blocks
}

// textNodes turns runs into text nodes and merges neighbours with the
// same marks. An image becomes a link to it, unless it is in a link.
func (c *converter) textNodes(runs []run) []document.Block {
	var nodes []document.Block

	for _, r := range runs {
		t := document.Block{Type: document.BlockNodeText, Text: r.text, Marks: r.marks}

		switch {
		case r.soft, r.hard:
			t.Text = " "
		case r.image != nil:
			if r.image.remote() {
				c.addLoss(LossRemoteImage, r.image.line)
			} else {
				c.addLoss(LossImageInText, r.image.line)
			}

			t.Text = cmp.Or(r.image.alt, r.image.src)
			if !r.image.linked {
				t.Marks = withMark(r.marks, newLinkMark(r.image.src, r.image.title, r.image.wikilink))
			}
		}

		// the schema refuses an empty text node, as an image with no alt
		// text and no target would make.
		if t.Text == "" {
			continue
		}

		nodes = append(nodes, t)
	}

	return trimText(mergeText(nodes))
}

// mergeText joins neighbouring text nodes with the same marks. Each joined
// text is built once, because adding to a growing string copies all of it
// again.
func mergeText(nodes []document.Block) []document.Block {
	out := make([]document.Block, 0, len(nodes))

	for i := 0; i < len(nodes); {
		end := i + 1
		for end < len(nodes) && nodes[i].Type == document.BlockNodeText && nodes[end].Type == document.BlockNodeText &&
			slices.EqualFunc(nodes[i].Marks, nodes[end].Marks, document.Mark.Equal) {
			end++
		}

		if end-i > 1 {
			var text strings.Builder
			for _, n := range nodes[i:end] {
				text.WriteString(n.Text)
			}

			nodes[i].Text = text.String()
		}

		out = append(out, nodes[i])
		i = end
	}

	return out
}

// newImageBlock returns the image block img stands for.
func newImageBlock(img *image) document.Block {
	attrs := document.Attributes{
		document.AttrSrc: img.src,
		document.AttrAlt: img.alt,
	}

	if img.title != "" {
		attrs[document.AttrTitle] = img.title
	}

	if img.wikilink {
		attrs[_attrWikilink] = true
	}

	return newBlock(document.BlockNodeImageBlock, attrs, nil)
}

// trimText drops the white space at both ends of nodes, and the nodes
// left empty by it. Code keeps its spaces, since they are part of it.
func trimText(nodes []document.Block) []document.Block {
	for len(nodes) > 0 && !hasMark(nodes[0].Marks, _markCode) {
		nodes[0].Text = strings.TrimLeft(nodes[0].Text, " \t")
		if nodes[0].Text != "" {
			break
		}

		nodes = nodes[1:]
	}

	for len(nodes) > 0 && !hasMark(nodes[len(nodes)-1].Marks, _markCode) {
		last := &nodes[len(nodes)-1]

		last.Text = strings.TrimRight(last.Text, " \t")
		if last.Text != "" {
			break
		}

		nodes = nodes[:len(nodes)-1]
	}

	return nodes
}

// withMark returns marks with m added, replacing a mark of the same type.
func withMark(marks []document.Mark, m document.Mark) []document.Mark {
	out := slices.Clone(marks)

	for i, existing := range out {
		if existing.Type == m.Type {
			out[i] = m

			return out
		}
	}

	return append(out, m)
}

// hasMark reports whether marks hold a mark of type typ.
func hasMark(marks []document.Mark, typ string) bool {
	return slices.ContainsFunc(marks, func(m document.Mark) bool { return m.Type == typ })
}

// newLinkMark returns a link mark to href. A wikilink's href is a page or
// file name that is resolved later.
func newLinkMark(href, title string, wikilink bool) document.Mark {
	attrs := document.Attributes{_attrHref: href}

	if title != "" {
		attrs[document.AttrTitle] = title
	}

	if wikilink {
		attrs[_attrWikilink] = true
	}

	return document.Mark{Type: _markLink, Attrs: attrs}
}

// codeSpanValue returns the text of a code span. Its line ends read as
// spaces.
func codeSpanValue(n *ast.CodeSpan, src []byte) string {
	var sb strings.Builder

	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if t, ok := child.(*ast.Text); ok {
			sb.WriteString(strings.ReplaceAll(string(t.Segment.Value(src)), "\n", " "))
		}
	}

	return sb.String()
}
