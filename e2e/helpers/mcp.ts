import { createHash, randomUUID } from "node:crypto"
import { Client } from "@modelcontextprotocol/sdk/client/index.js"
import { StreamableHTTPClientTransport } from "@modelcontextprotocol/sdk/client/streamableHttp.js"
import {
	expect,
	type APIRequestContext,
	type APIResponse,
	type Locator,
	type Page,
} from "@playwright/test"
import { BASE_URL, MCP_REDIRECT_URL } from "./config"
import { t } from "./i18n"
import { visit } from "./page"
import { openSettings, openSettingsPage } from "./settings"

// the mcp surface of an instance, which is also the OAuth resource a token
// is bound to.
function mcpURL(origin: string): string {
	return `${origin}/core/api/mcp`
}

interface AuthorizationServer {
	authorization_endpoint: string
	token_endpoint: string
	registration_endpoint: string
}

export interface MCPTokens {
	access_token: string
	// absent unless the grant carries the offline_access scope.
	refresh_token?: string
}

async function authorizationServer(
	request: APIRequestContext,
	origin: string,
): Promise<AuthorizationServer> {
	const metadata = await request.get(
		`${origin}/.well-known/oauth-authorization-server`,
	)
	expect(metadata.ok()).toBe(true)

	return (await metadata.json()) as AuthorizationServer
}

// authorizeMCPClient walks the whole flow a real MCP client walks:
// discover the authorization server, register for a client id (RFC
// 7591), send the signed-in user through the consent screen, and trade
// the resulting code for a token with PKCE. Nothing is minted behind the
// product's back, so the token that comes back carries whatever
// organization the user actually granted it for.
export async function authorizeMCPClient(
	page: Page,
	request: APIRequestContext,
	scope = "documents:read",
	origin = BASE_URL,
): Promise<string> {
	const clientId = await registerMCPClient(request, origin)
	const tokens = await grantMCPClient(page, request, clientId, scope, origin)

	return tokens.access_token
}

// registerMCPClient returns the id of a new client. It leaves out
// application_type, as many real clients do.
export async function registerMCPClient(
	request: APIRequestContext,
	origin = BASE_URL,
): Promise<string> {
	const server = await authorizationServer(request, origin)
	const registration = await request.post(server.registration_endpoint, {
		data: {
			client_name: `e2e-${randomUUID()}`,
			redirect_uris: [MCP_REDIRECT_URL],
			grant_types: ["authorization_code", "refresh_token"],
			response_types: ["code"],
			token_endpoint_auth_method: "none",
		},
	})
	expect(registration.ok()).toBe(true)

	const client = (await registration.json()) as { client_id: string }

	return client.client_id
}

// grantMCPClient has the signed-in user approve the client and returns the
// tokens it gets. The user changes the permissions in choose.
export async function grantMCPClient(
	page: Page,
	request: APIRequestContext,
	clientId: string,
	scope: string,
	origin = BASE_URL,
	choose?: () => Promise<void>,
): Promise<MCPTokens> {
	const resource = mcpURL(origin)
	const server = await authorizationServer(request, origin)

	const verifier = `${randomUUID()}${randomUUID()}`
	const challenge = createHash("sha256").update(verifier).digest("base64url")

	const authorize = new URL(server.authorization_endpoint)
	authorize.searchParams.set("response_type", "code")
	authorize.searchParams.set("client_id", clientId)
	authorize.searchParams.set("redirect_uri", MCP_REDIRECT_URL)
	authorize.searchParams.set("scope", scope)
	authorize.searchParams.set("code_challenge", challenge)
	authorize.searchParams.set("code_challenge_method", "S256")
	authorize.searchParams.set("state", randomUUID())
	authorize.searchParams.set("resource", resource)

	await visit(page, authorize.toString())
	await choose?.()
	await page.getByRole("button", { name: t("oauth.consent.approve") }).click()
	await page.waitForURL(/[?&]code=/)

	const code = new URL(page.url()).searchParams.get("code")
	expect(code).not.toBeNull()

	const token = await request.post(server.token_endpoint, {
		form: {
			grant_type: "authorization_code",
			code: code ?? "",
			redirect_uri: MCP_REDIRECT_URL,
			client_id: clientId,
			code_verifier: verifier,
			resource,
		},
	})
	expect(token.ok()).toBe(true)

	return (await token.json()) as MCPTokens
}

// refreshMCPClient trades a refresh token the way a client does once its
// access token expires.
export async function refreshMCPClient(
	request: APIRequestContext,
	clientId: string,
	refreshToken: string,
): Promise<APIResponse> {
	const server = await authorizationServer(request, BASE_URL)

	return request.post(server.token_endpoint, {
		form: {
			grant_type: "refresh_token",
			refresh_token: refreshToken,
			client_id: clientId,
			resource: mcpURL(BASE_URL),
		},
	})
}

// connectMCPClient points the official MCP client at core's surface with
// the given bearer token, which is what a third-party client does with
// the token the flow above produced.
export async function connectMCPClient(
	token: string,
	origin = BASE_URL,
): Promise<Client> {
	const client = new Client({ name: "oxynote-e2e", version: "1.0.0" })

	await client.connect(
		new StreamableHTTPClientTransport(new URL(mcpURL(origin)), {
			requestInit: {
				headers: { authorization: `Bearer ${token}` },
			},
		}),
	)

	return client
}

// openMCPClientAction opens the settings and picks an action from the
// client's options menu. It returns the action's dialog.
export async function openMCPClientAction(
	page: Page,
	workspaceName: string,
	action: "update" | "removal",
): Promise<Locator> {
	const settings = await openSettings(page, workspaceName)
	await openSettingsPage(settings, t("settings.mcp.title"))
	await mcpClientOptions(settings).click()
	await page
		.getByRole("menuitem", {
			name: t(
				action === "update"
					? "settings.mcp.options.update"
					: "settings.mcp.options.remove",
			),
		})
		.click()

	return page.getByRole("dialog", {
		name: t(`settings.action-modals.mcp-client-${action}.title`),
	})
}

// mcpClientOptions finds the options button of the only client, or of the
// one with the given name.
export function mcpClientOptions(settings: Locator, name = ""): Locator {
	return settings.getByRole("button", {
		name: t("settings.mcp.option-button-screen-reader-hint", { name }).trim(),
	})
}

// setMCPAccess picks the access of one category, whose list must be open.
export async function setMCPAccess(
	page: Page,
	category: string,
	access: "off" | "read" | "write",
): Promise<void> {
	await page
		.getByRole("combobox", {
			name: t(`settings.mcp.permissions.categories.${category}`),
		})
		.click()
	// "Read" is also the start of "Read and write"
	await page
		.getByRole("option")
		.filter({
			has: page.getByText(t(`settings.mcp.permissions.access.${access}`), {
				exact: true,
			}),
		})
		.click()
}

// documentResourceURI is how the mcp surface addresses one branch of a
// document; every resource names a branch.
export function documentResourceURI(id: string, branchId: string): string {
	return `oxynote://documents/${id}/branches/${branchId}`
}
