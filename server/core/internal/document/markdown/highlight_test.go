package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_inlineHighlight_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindHighlight, (&inlineHighlight{}).Kind())
}

func Test_inlineHighlight_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&inlineHighlight{}).Dump(nil, 0)
	}), "Highlight")
}

func Test_highlightParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'='}, highlightParser{}.Trigger())
}

func Test_highlightParser_Parse(t *testing.T) {
	cc := map[string]struct {
		Line    string
		Result  bool
		Advance int
	}{
		"Highlight":     {Line: "==a== b", Result: true, Advance: len("==a==")},
		"Not closed":    {Line: "==a b"},
		"Single equals": {Line: "=a=="},
		"Two equals":    {Line: "=="},
		"Unmatched backtick": {
			Line:    "==a ` b==",
			Result:  true,
			Advance: len("==a ` b=="),
		},
		"Double backticks": {Line: "==outside ``==inside==`` tail"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			reader := text.NewReader([]byte(c.Line))

			n := highlightParser{}.Parse(nil, reader, parser.NewContext())
			assert.Equal(t, c.Result, n != nil)

			_, pos := reader.Position()
			assert.Equal(t, c.Advance, pos.Start)
		})
	}
}

func Test_highlightSpanEnd(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result int
	}{
		"Highlight":            {Src: "==a== b", Result: len("==a==")},
		"Code span hides it":   {Src: "==outside `==inside==` tail", Result: -1},
		"Unmatched backtick":   {Src: "==a ` b==", Result: len("==a ` b==")},
		"Double backticks":     {Src: "==outside ``==inside==`` tail", Result: -1},
		"Escaped backtick":     {Src: "==a \\` b== c", Result: len("==a \\` b==")},
		"Code span over lines": {Src: "==a ` b== c\nx`", Result: -1},
		"Escaped equals":       {Src: "==a\\== b", Result: -1},
		"Backslash in code span": {
			Src:    "==a `b\\` c== `d`",
			Result: len("==a `b\\` c=="),
		},
		"Different run lengths": {Src: "==a `` b==\nx`", Result: len("==a `` b==")},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			block := text.NewReader([]byte(c.Src))

			assert.Equal(t, c.Result, highlightSpanEnd(block))
		})
	}
}

func Test_highlightSpanEndEarlierRun(t *testing.T) {
	t.Parallel()

	block := text.NewReader([]byte("a `\n==b ` c=="))
	block.AdvanceLine()

	assert.Equal(t, len("==b ` c=="), highlightSpanEnd(block))
}

func Test_highlights_Extend(t *testing.T) {
	t.Parallel()

	md := goldmark.New()
	highlights{}.Extend(md)

	root := md.Parser().Parse(text.NewReader([]byte("a ==b== c")))

	find[*inlineHighlight](t, root)
}
