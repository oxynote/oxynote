import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	runInApp,
} from "./test-helpers"
import useMCPAPI from "./useMCPAPI"

function makeMCPAPI() {
	return runInApp(() => useMCPAPI())
}

const stubClient: MCPClient = {
	id: "https://client.test/id",
	consentId: "consent1",
	name: null,
	registeredName: "Claude Code",
	permissions: MCP_PRESETS.read,
	authorizedAt: "2026-08-21T10:00:00.000Z",
	lastUsedAt: null,
}

describe("useMCPAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(clearQueryCache)

	afterEach(disposeMockEndpoints)

	describe("fetchClients", () => {
		it("fetches the clients the user approved", async ({ expect }) => {
			const calls = mockEndpoint("GET", "/api/mcp-clients/self", () => [
				stubClient,
			])
			const api = makeMCPAPI()
			const result = await api.fetchClients.refresh()

			expect(result.data).toEqual([stubClient])
			expect(calls).toHaveLength(1)
		})
	})

	describe("fetchTools", () => {
		it("fetches the tools a client can be offered", async ({ expect }) => {
			const tool = { name: "list_tags", category: "tags", write: false }
			const calls = mockEndpoint("GET", "/api/mcp-tools", () => [tool])
			const api = makeMCPAPI()
			const result = await api.fetchTools.refresh()

			expect(result.data).toEqual([tool])
			expect(calls).toHaveLength(1)
		})
	})

	describe("updateClient", () => {
		it("saves the client under its encoded id and refreshes the list", async ({
			expect,
		}) => {
			const updates = mockEndpoint(
				"PUT",
				// the test server decodes the colon, but not the slashes
				"/api/mcp-clients/https:%2F%2Fclient.test%2Fid",
				() => ({}),
			)
			const reads = mockEndpoint("GET", "/api/mcp-clients/self", () => [])
			const api = makeMCPAPI()
			await api.fetchClients.refresh()

			const req = { name: "Laptop", permissions: MCP_PRESETS.write }
			await api.updateClient.mutateAsync({ clientId: stubClient.id, req })

			expect(updates).toHaveLength(1)
			expect(updates[0]?.body).toEqual(req)
			expect(reads).toHaveLength(2)
		})
	})

	describe("removeClient", () => {
		it("deletes the consent and refreshes the list", async ({ expect }) => {
			const removals = mockEndpoint(
				"POST",
				"http://test.local/auth-realtime/api/auth/oauth2/delete-consent",
				() => ({}),
			)
			const reads = mockEndpoint("GET", "/api/mcp-clients/self", () => [])
			const api = makeMCPAPI()
			await api.fetchClients.refresh()
			await api.removeClient.mutateAsync("consent1")

			expect(removals).toHaveLength(1)
			expect(removals[0]?.body).toEqual({ id: "consent1" })
			expect(reads).toHaveLength(2)
		})
	})

	describe("fetchPublicClient", () => {
		it("fetches a client's public fields", async ({ expect }) => {
			const clientCalls = mockEndpoint(
				"GET",
				"http://test.local/auth-realtime/api/auth/oauth2/public-client",
				() => ({ client_id: "client1", client_name: "Claude Code" }),
			)
			const api = makeMCPAPI()
			const result = await api.fetchPublicClient("client1")

			expect(result).toEqual({
				client_id: "client1",
				client_name: "Claude Code",
			})
			expect(clientCalls).toHaveLength(1)
		})
	})

	describe("decideConsent", () => {
		it("posts the decision with the page's oauth query", async ({ expect }) => {
			const consentCalls = mockEndpoint(
				"POST",
				"http://test.local/auth-realtime/api/auth/oauth2/consent",
				() => ({ redirect: true, url: "https://client.test/cb?code=abc" }),
			)
			const api = makeMCPAPI()
			const result = await api.decideConsent(true, "?client_id=client1")

			expect(result).toEqual({
				redirect: true,
				url: "https://client.test/cb?code=abc",
			})
			expect(consentCalls).toHaveLength(1)
			expect(consentCalls[0]?.body).toEqual({
				accept: true,
				oauth_query: "?client_id=client1",
			})
		})
	})
})
