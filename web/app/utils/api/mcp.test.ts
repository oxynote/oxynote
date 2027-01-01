import { describe, it } from "vitest"
import {
	MCP_PRESETS,
	mcpLevel,
	type MCPClient,
	type MCPPermissions,
	requestedMCPPermissions,
	withMCPAccess,
} from "./mcp"

const READ_ONLY_DOCUMENTS: MCPPermissions = {
	...MCP_PRESETS.read,
	dataSources: "off",
}

describe("mcpLevel", () => {
	it.for([
		{ name: "read everywhere", input: MCP_PRESETS.read, expected: "read" },
		{ name: "write everywhere", input: MCP_PRESETS.write, expected: "write" },
		{
			name: "data sources off",
			input: READ_ONLY_DOCUMENTS,
			expected: "custom",
		},
		{
			name: "one category below write",
			input: { ...MCP_PRESETS.write, hooks: "read" as const },
			expected: "custom",
		},
	])("names $name as $expected", ({ input, expected }, { expect }) => {
		expect(mcpLevel(input)).toBe(expected)
	})
})

describe("withMCPAccess", () => {
	it("changes only the given category", ({ expect }) => {
		expect(withMCPAccess(MCP_PRESETS.write, "tags", "read")).toEqual({
			...MCP_PRESETS.write,
			tags: "read",
		})
	})

	it("drops tags, variables and hooks to read together with documents", ({
		expect,
	}) => {
		const input = { ...MCP_PRESETS.write, dataSources: "off" as const }

		expect(withMCPAccess(input, "documents", "read")).toEqual(
			READ_ONLY_DOCUMENTS,
		)
	})

	it("raises documents alone", ({ expect }) => {
		expect(withMCPAccess(MCP_PRESETS.read, "documents", "write")).toEqual({
			...MCP_PRESETS.read,
			documents: "write",
		})
	})
})

describe("requestedMCPPermissions", () => {
	it.for([
		{
			name: "reading",
			input: ["documents:read"],
			expected: READ_ONLY_DOCUMENTS,
		},
		{
			name: "data sources",
			input: ["documents:read", "data-sources:read"],
			expected: MCP_PRESETS.read,
		},
		{
			name: "writing",
			input: ["documents:read", "documents:write"],
			expected: { ...MCP_PRESETS.write, dataSources: "off" },
		},
		{
			name: "everything",
			input: ["documents:read", "documents:write", "data-sources:read"],
			expected: MCP_PRESETS.write,
		},
	])(
		"starts a new client from its request for $name",
		({ input, expected }, { expect }) => {
			expect(requestedMCPPermissions(input)).toEqual(expected)
		},
	)

	it("keeps a connected client's saved choices, whatever it asks for", ({
		expect,
	}) => {
		const client: MCPClient = {
			id: "client1",
			consentId: "consent1",
			name: null,
			registeredName: null,
			permissions: { ...READ_ONLY_DOCUMENTS, documents: "write" },
			authorizedAt: "2026-01-02T00:00:00Z",
			lastUsedAt: null,
		}

		expect(
			requestedMCPPermissions(
				["documents:read", "documents:write", "data-sources:read"],
				client,
			),
		).toEqual(client.permissions)
	})
})
