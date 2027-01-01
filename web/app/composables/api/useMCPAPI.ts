const MCP_QUERY_KEYS = {
	clients: ["mcp", "clients"] as const,
	tools: ["mcp", "tools"] as const,
}

export default function () {
	const { $authRealtimeAPIClient, $coreAPIClient } = useNuxtApp()
	const queryCache = useQueryCache()

	// the MCP clients the user has approved
	const fetchClients = useQuery({
		key: MCP_QUERY_KEYS.clients,
		query: async () => {
			return await $coreAPIClient<MCPClient[]>(`/api/mcp-clients/self`, {
				method: "GET",
			})
		},
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 60 * 1000, // 1 min
	})

	// the tools a client can be offered. They change only with a release.
	const fetchTools = useQuery({
		key: MCP_QUERY_KEYS.tools,
		query: async () => {
			return await $coreAPIClient<MCPTool[]>(`/api/mcp-tools`, {
				method: "GET",
			})
		},
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: Infinity,
	})

	const updateClient = useMutation({
		mutation: async ({
			clientId,
			req,
		}: {
			clientId: string
			req: MCPClientUpdateRequest
		}) => {
			// a client id can be a URL
			await $coreAPIClient(`/api/mcp-clients/${encodeURIComponent(clientId)}`, {
				method: "PUT",
				body: req,
			})
		},
		onSettled: () =>
			queryCache.invalidateQueries({ key: MCP_QUERY_KEYS.clients }),
	})

	// deleting the consent cuts off the client's tokens immediately
	const removeClient = useMutation({
		mutation: async (consentId: string) => {
			await $authRealtimeAPIClient(`/api/auth/oauth2/delete-consent`, {
				method: "POST",
				body: { id: consentId },
			})
		},
		onSettled: () =>
			queryCache.invalidateQueries({ key: MCP_QUERY_KEYS.clients }),
	})

	async function fetchPublicClient(clientId: string) {
		return await $authRealtimeAPIClient<OAuthPublicClient>(
			`/api/auth/oauth2/public-client`,
			{ method: "GET", query: { client_id: clientId } },
		)
	}

	// answers a pending authorization request from the consent page.
	// oauthQuery is the consent page's own (signed) query string, which
	// tells the server which request is being decided.
	async function decideConsent(accept: boolean, oauthQuery: string) {
		return await $authRealtimeAPIClient<OAuthConsentDecision>(
			`/api/auth/oauth2/consent`,
			{
				method: "POST",
				body: { accept, oauth_query: oauthQuery },
			},
		)
	}

	return {
		fetchClients,
		fetchTools,
		updateClient,
		removeClient,
		fetchPublicClient,
		decideConsent,
	}
}
