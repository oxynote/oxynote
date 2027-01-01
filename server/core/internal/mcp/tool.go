package mcp

import (
	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
)

// All available Category constants. Their values match the JSON names of the
// Permissions fields.
const (
	// CategoryDocuments is the tools for documents and their blocks.
	CategoryDocuments Category = "documents"

	// CategoryTags is the tools for tags.
	CategoryTags Category = "tags"

	// CategoryVariables is the tools for variables and their groups.
	CategoryVariables Category = "variables"

	// CategoryHooks is the tools for hooks.
	CategoryHooks Category = "hooks"

	// CategoryDataSources is the tools that query data sources.
	CategoryDataSources Category = "dataSources"
)

// Category names the tools a user gives a client access to together.
type Category string

// Tool describes a tool an MCP client can be offered.
type Tool struct {
	// Name is the name the client calls the tool by.
	Name tools.Name `json:"name"`

	// Category specifies which permission the tool needs.
	Category Category `json:"category"`

	// Write indicates the tool needs write access to its category.
	Write bool `json:"write"`
}

// NewTool creates a fresh instance of Tool. It reports false for a tool that
// is not offered to MCP clients.
func NewTool(info tools.Info) (Tool, bool) {
	category, ok := toolCategory(info.Traits)
	if !ok {
		return Tool{}, false
	}

	return Tool{
		Name:     info.Name,
		Category: category,
		Write:    info.Traits.Write,
	}, true
}

// toolCategory returns the category of a tool with the given traits. A tool
// of an unknown group has none, so it is never offered by accident.
func toolCategory(tr tools.Traits) (Category, bool) {
	if tr.Internal {
		return "", false
	}

	if tr.DataSource {
		return CategoryDataSources, true
	}

	switch tr.Group {
	case "":
		return CategoryDocuments, true
	case tools.GroupTags:
		return CategoryTags, true
	case tools.GroupVariables:
		return CategoryVariables, true
	case tools.GroupHooks:
		return CategoryHooks, true
	case tools.GroupDataSources:
		return CategoryDataSources, true
	default:
		return "", false
	}
}
