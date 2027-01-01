package mcp

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/assistant/tools"
	toolsMock "github.com/oxynote/oxynote/server/core/internal/assistant/tools/_mock"
	"github.com/oxynote/oxynote/server/core/internal/document"
	mcpCore "github.com/oxynote/oxynote/server/core/internal/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _readToolNames is every tool a client gets that may read everything but
// data sources.
var _readToolNames = []string{
	"list_documents",
	"get_document",
	"list_tags",
	"list_hooks",
	"list_variables",
	"search_documents",
}

// _documentWriteToolNames is every tool that write access to documents adds.
var _documentWriteToolNames = []string{
	"create_document",
	"delete_document",
	"update_document",
	"insert_blocks",
	"replace_blocks",
	"delete_block",
	"move_block",
}

// _tagWriteToolNames is every tool that write access to tags adds.
var _tagWriteToolNames = []string{
	"create_tag",
	"update_tag",
	"delete_tag",
	"set_tag_assignment",
}

// _variableWriteToolNames is every tool that write access to variables adds.
var _variableWriteToolNames = []string{
	"create_variable_group",
	"update_variable_group",
	"delete_variable_group",
	"create_variable",
	"update_variable",
	"delete_variable",
	"set_variable_value",
}

// _hookWriteToolNames is every tool that write access to hooks adds.
var _hookWriteToolNames = []string{
	"create_hook",
	"update_hook",
	"delete_hook",
}

// _dataSourceToolNames is every tool that read access to data sources adds.
var _dataSourceToolNames = []string{
	"list_data_sources",
	"get_data_source_metadata",
	"list_metric_labels",
	"list_metric_series",
	"list_log_fields",
	"list_trace_fields",
	"query_data_source",
}

func Test_Handler_server(t *testing.T) {
	t.Parallel()

	// with returns the read permissions changed by fn.
	with := func(fn func(*mcpCore.Permissions)) mcpCore.Permissions {
		p := _readPermissions
		fn(&p)

		return p
	}

	cc := map[string]struct {
		Permissions mcpCore.Permissions
		Names       []string
		Check       func(t *testing.T, defs map[string]map[string]any)
	}{
		// a listed tool reaches the wire as its own description: the
		// tool's prose, the tool's argument schema, and the annotations a
		// client gates calls on.
		"Read lists the read tools": {
			Permissions: _readPermissions,
			Names:       _readToolNames,
			Check: func(t *testing.T, defs map[string]map[string]any) {
				t.Helper()

				get := defs["get_document"]
				require.NotNil(t, get)

				assert.NotEmpty(t, get["description"])

				schema, ok := get["inputSchema"].(map[string]any)
				require.True(t, ok, "inputSchema: %v", get["inputSchema"])
				assert.Equal(t, "object", schema["type"])
				assert.Contains(t, schema["properties"], "document_id")
				assert.Contains(t, schema["properties"], "branch_id")
				assert.Equal(t, []any{"document_id", "branch_id"}, schema["required"])

				ann, ok := get["annotations"].(map[string]any)
				require.True(t, ok, "annotations: %v", get["annotations"])
				assert.Equal(t, true, ann["readOnlyHint"])
				assert.Equal(t, false, ann["openWorldHint"])

				// a tool with no required arguments says nothing about
				// them. A null here is not a valid "required" and a strict
				// client may reject it.
				list := defs["list_documents"]
				require.NotNil(t, list)

				schema, ok = list["inputSchema"].(map[string]any)
				require.True(t, ok)
				assert.NotContains(t, schema, "required")
			},
		},
		"Documents write adds the document write tools": {
			Permissions: with(func(p *mcpCore.Permissions) { p.Documents = mcpCore.AccessWrite }),
			Names:       slices.Concat(_readToolNames, _documentWriteToolNames),
		},
		"Tags write adds the tag write tools": {
			Permissions: with(func(p *mcpCore.Permissions) {
				p.Documents = mcpCore.AccessWrite
				p.Tags = mcpCore.AccessWrite
			}),
			Names: slices.Concat(_readToolNames, _documentWriteToolNames, _tagWriteToolNames),
		},
		"Variables write adds the variable write tools": {
			Permissions: with(func(p *mcpCore.Permissions) {
				p.Documents = mcpCore.AccessWrite
				p.Variables = mcpCore.AccessWrite
			}),
			Names: slices.Concat(_readToolNames, _documentWriteToolNames, _variableWriteToolNames),
		},
		"Hooks write adds the hook write tools": {
			Permissions: with(func(p *mcpCore.Permissions) {
				p.Documents = mcpCore.AccessWrite
				p.Hooks = mcpCore.AccessWrite
			}),
			Names: slices.Concat(_readToolNames, _documentWriteToolNames, _hookWriteToolNames),
		},
		// a data-source tool reaches the wire as a read that reaches
		// outside Oxynote.
		"Data sources read adds the data-source tools": {
			Permissions: with(func(p *mcpCore.Permissions) { p.DataSources = mcpCore.AccessRead }),
			Names:       slices.Concat(_readToolNames, _dataSourceToolNames),
			Check: func(t *testing.T, defs map[string]map[string]any) {
				t.Helper()

				query := defs["query_data_source"]
				require.NotNil(t, query)

				assert.NotEmpty(t, query["description"])

				schema, ok := query["inputSchema"].(map[string]any)
				require.True(t, ok, "inputSchema: %v", query["inputSchema"])
				assert.Contains(t, schema["properties"], "data_source_id")
				assert.Equal(t, []any{"data_source_id", "query"}, schema["required"])

				ann, ok := query["annotations"].(map[string]any)
				require.True(t, ok, "annotations: %v", query["annotations"])
				assert.Equal(t, true, ann["readOnlyHint"])

				// the connection points at a system Oxynote does not own,
				// so the world a data-source tool works in is open.
				assert.Equal(t, true, ann["openWorldHint"])
			},
		},
		"Full permissions list every tool": {
			Permissions: mcpCore.Permissions{
				Documents:   mcpCore.AccessWrite,
				Tags:        mcpCore.AccessWrite,
				Variables:   mcpCore.AccessWrite,
				Hooks:       mcpCore.AccessWrite,
				DataSources: mcpCore.AccessRead,
			},
			Names: slices.Concat(
				_readToolNames,
				_documentWriteToolNames,
				_tagWriteToolNames,
				_variableWriteToolNames,
				_hookWriteToolNames,
				_dataSourceToolNames,
			),
			// the web app lists the tools through the same constructor.
			Check: func(t *testing.T, defs map[string]map[string]any) {
				t.Helper()

				var listed int

				for _, e := range stubSet(&toolsMock.DB{}).Entries() {
					if tl, ok := mcpCore.NewTool(e.Info); ok {
						assert.Contains(t, defs, string(tl.Name))

						listed++
					}
				}

				assert.Len(t, defs, listed)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := &ManagerMock{
				ToolSetFunc: func(string, document.Actor) *tools.Set {
					return stubSet(&toolsMock.DB{})
				},
			}
			db := &DBMock{
				FetchMCPClientFunc: func(context.Context, string, string) (*mcpCore.Client, error) {
					return &mcpCore.Client{Permissions: c.Permissions}, nil
				},
			}
			hdl := prepHandler(t, stubSession(), man, db)

			code, payload := rpc(t, hdl, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
			require.Equal(t, http.StatusOK, code)
			require.NotNil(t, payload)

			result, ok := payload["result"].(map[string]any)
			require.True(t, ok, "payload: %v", payload)

			rawTools, ok := result["tools"].([]any)
			require.True(t, ok)

			defs := make(map[string]map[string]any, len(rawTools))

			for _, rt := range rawTools {
				tm, tok := rt.(map[string]any)
				require.True(t, tok)

				name, nok := tm["name"].(string)
				require.True(t, nok)

				defs[name] = tm
			}

			names := make([]string, 0, len(defs))
			for name := range defs {
				names = append(names, name)
			}

			assert.ElementsMatch(t, c.Names, names)

			// a tool that is not offered cannot be called either.
			for _, e := range stubSet(&toolsMock.DB{}).Entries() {
				name := string(e.Info.Name)
				if slices.Contains(c.Names, name) {
					continue
				}

				_, payload = rpc(t, hdl, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":{}}}`)
				require.Contains(t, payload, "error", name)
			}

			if c.Check != nil {
				c.Check(t, defs)
			}

			toolSetCalls := man.ToolSetCalls()
			require.NotEmpty(t, toolSetCalls)

			for _, call := range toolSetCalls {
				assert.Equal(t, "org1", call.OrgID)
				assert.Equal(t, document.MCPActor("user1", "client1"), call.Actor)
			}

			// listing the tools reads no document and no role, whatever the
			// permissions.
			assert.Empty(t, db.FetchDocumentTreeCalls())
			assert.Empty(t, db.FetchAccessIndexCalls())
		})
	}
}
