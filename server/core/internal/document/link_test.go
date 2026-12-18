package document

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_LinkScheme(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Href   string
		Result string
	}{
		"Scheme in upper case":                {Href: "HTTPS://x.test", Result: "https"},
		"Scheme split by white space":         {Href: " java\nscript:alert(1)", Result: "javascript"},
		"Scheme split by a control character": {Href: "\x01vb\tscript:x", Result: "vbscript"},
		"Scheme without slashes":              {Href: "tel:+1", Result: "tel"},
		"Path holding a colon":                {Href: "/docs/a:b"},
		"Fragment":                            {Href: "#top"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, LinkScheme(c.Href))
		})
	}
}

func Test_IsUnsafeLinkScheme(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Scheme string
		Result bool
	}{
		"JavaScript": {Scheme: "javascript", Result: true},
		"Data":       {Scheme: "data", Result: true},
		"Web":        {Scheme: "https", Result: false},
		"No scheme":  {Scheme: "", Result: false},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, IsUnsafeLinkScheme(c.Scheme))
		})
	}
}
