package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_converter_reportHighlights(t *testing.T) {
	cc := map[string]struct {
		Src   string
		Lines []int
	}{
		"Highlight":                   {Src: "a ==b c== d", Lines: []int{1}},
		"One character":               {Src: "==a==", Lines: []int{1}},
		"Single equals inside":        {Src: "==a=b==", Lines: []int{1}},
		"Two highlights on one line":  {Src: "==a== and ==b==", Lines: []int{1}},
		"Highlights on several lines": {Src: "==a==\n==b==\n\n- c\n- ==d==", Lines: []int{1, 2, 5}},
		"Formatting inside":           {Src: "==**a** ~~b~~==", Lines: []int{1}},
		"Formatting around":           {Src: "**==a==**", Lines: []int{1}},
		"Link inside":                 {Src: "==[a](u)==", Lines: []int{1}},
		"Wikilink inside":             {Src: "==[[a]]==", Lines: []int{1}},
		"Code span inside":            {Src: "==`a`==", Lines: []int{1}},
		"Image text":                  {Src: "![==a==](u.png)", Lines: []int{1}},
		"Heading":                     {Src: "# ==a==", Lines: []int{1}},
		"Table cell":                  {Src: "| a | b |\n|---|---|\n| c | ==d== |", Lines: []int{3}},
		"Footnote":                    {Src: "a[^1]\n\n[^1]: ==b==", Lines: []int{3}},
		"Two table cells":             {Src: "| a | b |\n|---|---|\n| c==1 | d==2 |"},
		"Code span":                   {Src: "`==a==`"},
		"Closer in a code span":       {Src: "==a `b==`"},
		"Code fence":                  {Src: "```\n==a==\n```"},
		"Link target":                 {Src: "[a](u?b==c&d==e)"},
		"Comparisons":                 {Src: "a == b or c == d"},
		"Space after the opener":      {Src: "== a=="},
		"Space before the closer":     {Src: "==a =="},
		"Longer run of equals":        {Src: "===a==="},
		"Escaped opener":              {Src: `\==a==`},
		"Escaped closer":              {Src: `==a\==`},
		"Not closed":                  {Src: "==a"},
		"Closed on the next line":     {Src: "==a\nb=="},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			conv, root := parse(c.Src)

			conv.reportHighlights(root)

			var losses []loss
			for _, line := range c.Lines {
				losses = append(losses, loss{Kind: LossHighlight, Line: line})
			}

			assert.Equal(t, losses, conv.losses)
		})
	}
}
