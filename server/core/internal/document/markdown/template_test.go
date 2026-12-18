package markdown

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/stretchr/testify/assert"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

func Test_templateTag_Kind(t *testing.T) {
	t.Parallel()

	assert.Equal(t, _kindTemplateTag, (&templateTag{}).Kind())
}

func Test_templateTag_Dump(t *testing.T) {
	assert.Contains(t, captureStdout(t, func() {
		(&templateTag{name: "tabs"}).Dump(nil, 0)
	}), "Name: tabs")
}

func Test_templateTag_argument(t *testing.T) {
	n := &templateTag{arguments: ` title="macOS" url='https://x.io' `}

	cc := map[string]struct {
		Name   string
		Result string
	}{
		"Double quotes": {Name: "title", Result: "macOS"},
		"Single quotes": {Name: "url", Result: "https://x.io"},
		"Missing":       {Name: "style"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, n.argument(c.Name))
		})
	}
}

func Test_templateParser_Trigger(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []byte{'{'}, templateParser{}.Trigger())
}

func Test_templateParser_Open(t *testing.T) {
	cc := map[string]struct {
		Line   string
		Result *templateTag
	}{
		"Tag":                {Line: `{% Tab title="a" %}` + "\n", Result: &templateTag{name: "tab", arguments: ` title="a" `}},
		"Tag with dashes":    {Line: "  {%- endtabs -%}", Result: &templateTag{name: "endtabs", arguments: " "}},
		"Indented line":      {Line: "    {% tabs %}"},
		"Text after the tag": {Line: "{% tabs %} a"},
		"Not a tag":          {Line: "{ a }"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			n, state := templateParser{}.Open(nil, text.NewReader([]byte(c.Line)), parser.NewContext())
			assert.Equal(t, parser.NoChildren, state)

			if c.Result == nil {
				assert.Nil(t, n)

				return
			}

			assert.Equal(t, c.Result.name, n.(*templateTag).name)
			assert.Equal(t, c.Result.arguments, n.(*templateTag).arguments)
		})
	}
}

func Test_templateParser_Continue(t *testing.T) {
	t.Parallel()

	assert.Equal(t, parser.Close, templateParser{}.Continue(nil, text.NewReader(nil), parser.NewContext()))
}

func Test_templateParser_Close(t *testing.T) {
	t.Parallel()

	n := &templateTag{name: "tabs"}

	templateParser{}.Close(n, text.NewReader(nil), parser.NewContext())
	assert.Equal(t, "tabs", n.name)
}

func Test_templateParser_CanInterruptParagraph(t *testing.T) {
	t.Parallel()

	assert.True(t, templateParser{}.CanInterruptParagraph())
}

func Test_templateParser_CanAcceptIndentedLine(t *testing.T) {
	t.Parallel()

	assert.False(t, templateParser{}.CanAcceptIndentedLine())
}

func Test_templateTags_Extend(t *testing.T) {
	t.Parallel()

	md := goldmark.New()
	templateTags{}.Extend(md)

	root := md.Parser().Parse(text.NewReader([]byte("a\n{% tabs %}")))
	assert.Equal(t, _kindTemplateTag, root.LastChild().Kind())
}

func Test_converter_templateTag(t *testing.T) {
	cc := map[string]struct {
		Src    string
		Result string
		Losses []loss
	}{
		"Group of tabs": {Src: "{% tabs %}", Result: `[]`},
		"End tag":       {Src: "{% endcode %}", Result: `[]`},
		"Tab": {
			Src:    `{% tab title="macOS" %}`,
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"macOS","marks":[{"type":"bold"}]}]}]`,
			Losses: []loss{{Kind: LossContentTab, Line: 1}},
		},
		"Tab with no title": {
			Src:    "{% tab %}",
			Result: `[]`,
			Losses: []loss{{Kind: LossContentTab, Line: 1}},
		},
		"Embed": {
			Src:    `{% embed url="https://x.io/v" %}`,
			Result: `[{"type":"paragraph","content":[{"type":"text","text":"https://x.io/v","marks":[{"type":"link","attrs":{"href":"https://x.io/v"}}]}]}]`,
			Losses: []loss{{Kind: LossTemplateTag, Line: 1}},
		},
		"Embed with an unsafe link": {
			Src:    `{% embed url="javascript:alert(1)" %}`,
			Result: `[]`,
			Losses: []loss{{Kind: LossTemplateTag, Line: 1}},
		},
		"Other tag": {
			Src:    `{% code title="a.go" %}`,
			Result: `[]`,
			Losses: []loss{{Kind: LossTemplateTag, Line: 1}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			blocks := conv.templateTag(find[*templateTag](t, root))
			if blocks == nil {
				blocks = []document.Block{}
			}

			assert.JSONEq(t, c.Result, blocksJSON(t, blocks))
			assert.Equal(t, c.Losses, conv.losses)
		})
	}
}
