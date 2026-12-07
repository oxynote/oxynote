package markdown

import (
	"bytes"
	"path"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// _wikilinkParserPriority runs the wikilink parser before goldmark's
	// link parser, which would read "[[" as two brackets.
	_wikilinkParserPriority = 199

	// _maxWikilinkBytes is the longest wikilink the parser looks for. The
	// parser runs at every bracket, so a long line of brackets would
	// otherwise be searched to its end from each one.
	_maxWikilinkBytes = 512
)

var (
	// _wikilinkClose closes a wikilink.
	_wikilinkClose = []byte("]]")

	// _kindWikilink is the node kind of wikilink.
	_kindWikilink = ast.NewNodeKind("Wikilink")

	// _imageExtensions lists the file extensions an embed shows as an
	// image.
	_imageExtensions = map[string]struct{}{
		".avif": {},
		".bmp":  {},
		".gif":  {},
		".jpeg": {},
		".jpg":  {},
		".png":  {},
		".svg":  {},
		".webp": {},
	}

	// _wikilinks is the goldmark extension that parses wikilinks.
	_wikilinks goldmark.Extender = wikilinks{}
)

// wikilink is an Obsidian [[target|label]] link or ![[target]] embed.
type wikilink struct {
	ast.BaseInline

	// target is the page or file the wikilink names.
	target string

	// label is the text written after the "|", if any.
	label string

	// embed indicates the ![[...]] form.
	embed bool
}

// Kind returns the wikilink's node kind.
func (n *wikilink) Kind() ast.NodeKind {
	return _kindWikilink
}

// Dump writes the wikilink for goldmark's debug output.
func (n *wikilink) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Target": n.target, "Label": n.label}, nil)
}

// text returns the text a wikilink shows: its label, or else its target.
func (n *wikilink) text() string {
	if n.label != "" {
		return n.label
	}

	return n.target
}

// isImage reports whether the wikilink names an image file. A #section
// after the file name does not count.
func (n *wikilink) isImage() bool {
	file := n.target
	if i := strings.IndexByte(file, '#'); i >= 0 {
		file = file[:i]
	}

	_, ok := _imageExtensions[strings.ToLower(path.Ext(file))]

	return ok
}

// wikilinkParser parses wikilinks and embeds.
type wikilinkParser struct{}

// Trigger returns the characters a wikilink or an embed starts with.
func (wikilinkParser) Trigger() []byte {
	return []byte{'[', '!'}
}

// Parse reads a wikilink that closes on the same line. An image embed's
// label that is a number, such as Obsidian's image width, is dropped.
func (wikilinkParser) Parse(_ ast.Node, block text.Reader, _ parser.Context) ast.Node {
	line, _ := block.PeekLine()

	embed := bytes.HasPrefix(line, []byte("![["))

	open := 2
	if embed {
		open = 3
	} else if !bytes.HasPrefix(line, []byte("[[")) {
		return nil
	}

	end := bytes.Index(line[open:min(len(line), open+_maxWikilinkBytes)], _wikilinkClose)
	if end <= 0 {
		return nil
	}

	// "[[1]](url)" and "[[1]][ref]" are links labelled "[1]".
	after := line[open+end+len(_wikilinkClose):]
	if len(after) > 0 && (after[0] == '(' || after[0] == '[') {
		return nil
	}

	inner := string(line[open : open+end])
	if strings.ContainsAny(inner, "[]") {
		return nil
	}

	// a table cell escapes the pipe, as in [[Page\|alias]].
	target, label := inner, ""
	if before, after, ok := strings.Cut(inner, "|"); ok {
		target, label = strings.TrimSuffix(before, `\`), strings.TrimSpace(after)
	}

	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}

	n := &wikilink{target: target, label: label, embed: embed}
	if embed && n.isImage() && strings.Trim(label, "0123456789x") == "" {
		n.label = ""
	}

	block.Advance(open + end + len(_wikilinkClose))

	return n
}

// wikilinks adds the wikilink parser to goldmark.
type wikilinks struct{}

// Extend registers the wikilink parser.
func (wikilinks) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(parser.WithInlineParsers(
		util.Prioritized(wikilinkParser{}, _wikilinkParserPriority),
	))
}
