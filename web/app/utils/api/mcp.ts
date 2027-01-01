export type MCPAccess = "off" | "read" | "write"

// what a client may do per category. Data sources are off or read, and
// every other category is read or write.
export interface MCPPermissions {
	documents: MCPAccess
	tags: MCPAccess
	variables: MCPAccess
	hooks: MCPAccess
	dataSources: MCPAccess
}

export type MCPCategory = keyof MCPPermissions

// one access for every category. "custom" is never stored: it names
// permissions that match neither preset.
export type MCPPreset = "read" | "write"
export type MCPLevel = MCPPreset | "custom"

// an MCP client as the user approved it.
export interface MCPClient {
	id: string
	consentId: string
	name: string | null
	registeredName: string | null
	permissions: MCPPermissions
	authorizedAt: string
	lastUsedAt: string | null
}

export interface MCPClientUpdateRequest {
	// a missing name keeps the current one
	name?: string
	permissions: MCPPermissions
}

export interface MCPTool {
	name: string
	category: MCPCategory
	write: boolean
}

// publicly visible OAuth client fields, as returned by
// /api/auth/oauth2/public-client (OAuth wire naming).
export interface OAuthPublicClient {
	client_id: string
	client_name?: string
	client_uri?: string
	logo_uri?: string
}

// the consent endpoint's answer: better-auth responds with a JSON
// redirect envelope ({redirect, url}) when called over fetch; the
// redirect_uri key covers the documented response shape.
export interface OAuthConsentDecision {
	redirect?: boolean
	url?: string
	redirect_uri?: string
}

export const MCP_CATEGORIES: MCPCategory[] = [
	"documents",
	"tags",
	"variables",
	"hooks",
	"dataSources",
]

export const MCP_PRESETS: Record<MCPPreset, MCPPermissions> = {
	read: {
		documents: "read",
		tags: "read",
		variables: "read",
		hooks: "read",
		dataSources: "read",
	},
	write: {
		documents: "write",
		tags: "write",
		variables: "write",
		hooks: "write",
		dataSources: "read",
	},
}

export function mcpLevel(permissions: MCPPermissions): MCPLevel {
	for (const preset of ["read", "write"] as const) {
		if (
			MCP_CATEGORIES.every(
				(category) => permissions[category] === MCP_PRESETS[preset][category],
			)
		) {
			return preset
		}
	}

	return "custom"
}

// writing tags, variables and hooks needs write access to documents, so
// they drop to read together with documents.
export function withMCPAccess(
	permissions: MCPPermissions,
	category: MCPCategory,
	access: MCPAccess,
): MCPPermissions {
	if (category === "documents" && access === "read") {
		return { ...MCP_PRESETS.read, dataSources: permissions.dataSources }
	}

	return { ...permissions, [category]: access }
}

// the choices an approval starts from. A client the user already connected
// keeps its saved ones, whatever it asks for now.
export function requestedMCPPermissions(
	scopes: string[],
	client?: MCPClient,
): MCPPermissions {
	if (client) {
		return client.permissions
	}

	return {
		...MCP_PRESETS[scopes.includes("documents:write") ? "write" : "read"],
		dataSources: scopes.includes("data-sources:read") ? "read" : "off",
	}
}
