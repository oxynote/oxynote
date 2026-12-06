package markdown

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_pickerLanguage(t *testing.T) {
	cc := map[string]struct {
		Name   string
		Result string
	}{
		"Alias":            {Name: "TS", Result: "typescript"},
		"Picker id":        {Name: "Go", Result: "go"},
		"Unknown language": {Name: "Dockerfile", Result: "Dockerfile"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, pickerLanguage(c.Name))
		})
	}
}
