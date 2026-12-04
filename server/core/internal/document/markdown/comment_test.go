package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_comment_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindComment, (&comment{}).Kind())
}

func Test_comment_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&comment{}).Dump(nil, 0)
	}), "Comment")
}

func Test_inlineComment_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindComment, (&inlineComment{}).Kind())
}

func Test_inlineComment_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&inlineComment{}).Dump(nil, 0)
	}), "Comment")
}

func Test_commentParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'%'}, commentParser{}.Trigger())
}

func Test_commentParser_Open(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result bool
	}{
		"Comment block":        {Src: "%%\na\n %% ", Result: true},
		"Comment never closed": {Src: "%%\na"},
		"Inline comment":       {Src: "%%a%%\n%%"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			n, state := commentParser{}.Open(nil, text.NewReader([]byte(c.Src)), parser.NewContext())
			assert.Equal(t, parser.NoChildren, state)
			assert.Equal(t, c.Result, n != nil)
		})
	}
}

func Test_commentParser_Continue(t *testing.T) {
	cc := map[string]struct {
		Line  string
		State parser.State
	}{
		"Comment line": {Line: "a\n", State: parser.Continue | parser.NoChildren},
		"Closing line": {Line: "%%\n", State: parser.Close},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			reader := text.NewReader([]byte(c.Line))

			assert.Equal(t, c.State, commentParser{}.Continue(nil, reader, parser.NewContext()))

			_, pos := reader.Position()
			assert.Equal(t, len(c.Line)-1, pos.Start)
		})
	}
}

func Test_commentParser_Close(t *testing.T) {
	t.Parallel()

	n := &comment{}

	commentParser{}.Close(n, text.NewReader(nil), parser.NewContext())
	assert.False(t, n.HasChildren())
}

func Test_commentParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, commentParser{}.CanInterruptParagraph())
}

func Test_commentParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, commentParser{}.CanAcceptIndentedLine())
}

func Test_inlineCommentParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'%'}, inlineCommentParser{}.Trigger())
}

func Test_inlineCommentParser_Parse(t *testing.T) {
	cc := map[string]struct {
		Line    string
		Result  bool
		Advance int
	}{
		"Comment":        {Line: "%%a b%% c", Result: true, Advance: len("%%a b%%")},
		"Empty comment":  {Line: "%%%% c", Result: true, Advance: len("%%%%")},
		"Not closed":     {Line: "%%a"},
		"Single percent": {Line: "%a%%"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			reader := text.NewReader([]byte(c.Line))

			n := inlineCommentParser{}.Parse(nil, reader, parser.NewContext())
			assert.Equal(t, c.Result, n != nil)

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
		})
	}
}

func Test_comments_Extend(t *testing.T) {
	t.Parallel()

	md := goldmark.New()
	comments{}.Extend(md)

	root := md.Parser().Parse(text.NewReader([]byte("a %%b%%\n\n%%\nc\n%%")))
	assert.Equal(t, _kindComment, root.FirstChild().LastChild().Kind())
	assert.Equal(t, _kindComment, root.LastChild().Kind())
}
