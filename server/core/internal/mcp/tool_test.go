package mcp

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	"github.com/stretchr/testify/assert"
)

func Test_NewTool(t *testing.T) {
	t.Parallel()

	tl, ok := NewTool(tools.Info{Name: "internal", Traits: tools.Traits{Internal: true}})
	assert.False(t, ok)
	assert.Equal(t, Tool{}, tl)

	tl, ok = NewTool(tools.Info{Name: "create_tag", Traits: tools.Traits{Group: tools.GroupTags, Write: true}})
	assert.True(t, ok)
	assert.Equal(t, Tool{Name: "create_tag", Category: CategoryTags, Write: true}, tl)

	// a new tool in the registry must land in a category.
	for _, e := range tools.New(nil).Entries() {
		_, ok = NewTool(e.Info)
		assert.Equal(t, !e.Info.Traits.Internal, ok, e.Info.Name)
	}
}

func Test_toolCategory(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Traits   tools.Traits
		Category Category
		Found    bool
	}{
		"Internal":                  {Traits: tools.Traits{Internal: true, Group: tools.GroupTags}},
		"Unknown group":             {Traits: tools.Traits{Group: "unknown"}},
		"No group":                  {Category: CategoryDocuments, Found: true},
		"Tags":                      {Traits: tools.Traits{Group: tools.GroupTags}, Category: CategoryTags, Found: true},
		"Variables":                 {Traits: tools.Traits{Group: tools.GroupVariables}, Category: CategoryVariables, Found: true},
		"Hooks":                     {Traits: tools.Traits{Group: tools.GroupHooks}, Category: CategoryHooks, Found: true},
		"Data sources":              {Traits: tools.Traits{Group: tools.GroupDataSources}, Category: CategoryDataSources, Found: true},
		"Data source without group": {Traits: tools.Traits{DataSource: true}, Category: CategoryDataSources, Found: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			category, found := toolCategory(c.Traits)
			assert.Equal(t, c.Category, category)
			assert.Equal(t, c.Found, found)
		})
	}
}
