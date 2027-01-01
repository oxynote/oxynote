import { mockNuxtImport, mountSuspended } from "@nuxt/test-utils/runtime"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import type { RouteMiddleware } from "#app"
import type { RouteLocationNormalized } from "vue-router"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import {
	accessDropdowns,
	makeMCPClient,
	pickAccess,
} from "../components/settings/mcp/test-helpers"
import OAuthConsent from "./oauth-consent.vue"
import {
	clearTeleportedOverlays,
	findButtonByText,
	raisedToasts,
	settleMutations,
	t,
} from "../components/test-helpers"

// $authRealtimeAPIClient carries an absolute base url, so its requests
// match the absolute registration rather than a bare path
const AUTH_REALTIME_BASE = "http://test.local/auth-realtime/api/auth"
const CLIENT_URL = "/api/mcp-clients/client1"
const CALLBACK = "https://client.test/callback?code=abc"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// route.query is a readonly proxy, so the route itself is what a test
// arranges
const { useRouteMock, navigateToMock } = vi.hoisted(() => ({
	useRouteMock: vi.fn(),
	navigateToMock: vi.fn(),
}))

mockNuxtImport("useRoute", () => useRouteMock)
mockNuxtImport("navigateTo", () => navigateToMock)

function mockClientName(clientName: string) {
	return mockEndpoint(
		"GET",
		`${AUTH_REALTIME_BASE}/oauth2/public-client`,
		() => ({ client_id: "client1", client_name: clientName }),
	)
}

function mockDecision(respond: () => unknown) {
	return mockEndpoint("POST", `${AUTH_REALTIME_BASE}/oauth2/consent`, respond)
}

// the page reads its client and scopes off the query string
async function mountConsent(
	query = "?client_id=client1&scope=documents%3Aread",
) {
	useRouteMock.mockReturnValue({
		query: Object.fromEntries(new URLSearchParams(query).entries()),
	})

	const wrapper = await mountSuspended(OAuthConsent)
	await settleMutations()

	return wrapper
}

// the vue-sonner, useRoute and navigateTo module mocks are app-wide
// singletons every mount in the file shares, and the option lists are
// teleported into the shared <body>
describe("<oauth-consent>", { concurrent: false }, () => {
	// restoreMocks does not touch hand-made vi.fn() singletons in vitest 4
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		useRouteMock.mockReset()
		navigateToMock.mockReset()
		clearTeleportedOverlays()
		seedQueryData(["mcp", "tools"], [])
		mockEndpoint("GET", "/api/mcp-clients/self", () => [])
	})

	afterEach(disposeMockEndpoints)

	it("sends a visitor without a client id home", async ({ expect }) => {
		const to = { query: {} } as unknown as RouteLocationNormalized
		await pageMiddleware()(to, to)

		expect(navigateToMock).toHaveBeenCalledTimes(1)
		expect(navigateToMock).toHaveBeenCalledWith("/")
	})

	it("lets a visitor with a client id through", async ({ expect }) => {
		const to = {
			query: { client_id: "client1" },
		} as unknown as RouteLocationNormalized
		const result = await pageMiddleware()(to, to)

		expect(result).toBeUndefined()
		expect(navigateToMock).not.toHaveBeenCalled()
	})

	it("names the client asking for access", async ({ expect }) => {
		mockClientName("Claude Code")
		const wrapper = await mountConsent()

		expect(wrapper.text()).toContain("Claude Code")
	})

	it("falls back to the client id when the name cannot be read", async ({
		expect,
	}) => {
		mockEndpoint("GET", `${AUTH_REALTIME_BASE}/oauth2/public-client`, () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountConsent()

		expect(wrapper.text()).toContain("client1")
	})

	it.for([
		{ scope: "documents:read", level: "custom" },
		{ scope: "documents:read data-sources:read", level: "read" },
		{
			scope: "documents:read documents:write data-sources:read",
			level: "write",
		},
	])(
		"starts at the $level level for a new client asking for $scope",
		async ({ scope, level }, { expect }) => {
			mockClientName("Claude Code")
			const wrapper = await mountConsent(
				`?client_id=client1&scope=${encodeURIComponent(scope)}`,
			)

			expect(accessDropdowns(wrapper)[0]?.text()).toBe(
				t(`settings.mcp.permissions.levels.${level}.title`),
			)
		},
	)

	it("starts from the saved permissions of a connected client", async ({
		expect,
	}) => {
		mockClientName("Claude Code")
		mockEndpoint("GET", "/api/mcp-clients/self", () => [
			makeMCPClient({ permissions: MCP_PRESETS.read }),
		])
		const wrapper = await mountConsent(
			"?client_id=client1&scope=documents%3Aread%20documents%3Awrite",
		)

		expect(accessDropdowns(wrapper)[0]?.text()).toBe(
			t("settings.mcp.permissions.levels.read.title"),
		)
	})

	it.for([
		{ name: "without a cached list", cached: false },
		{ name: "with an outdated cached list", cached: true },
	])(
		"offers no approval when the saved permissions cannot be read, $name",
		async ({ cached }, { expect }) => {
			if (cached) {
				seedQueryData(["mcp", "clients"], [makeMCPClient()])
				await useQueryCache().invalidateQueries({ key: ["mcp", "clients"] })
			}

			mockClientName("Claude Code")
			mockEndpoint("GET", "/api/mcp-clients/self", () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountConsent()

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("oauth.consent.errors.load-failed.title") },
			])
			expect(accessDropdowns(wrapper)).toHaveLength(0)
			expect(
				findButtonByText(wrapper, t("oauth.consent.approve")).attributes(
					"disabled",
				),
			).toBeDefined()
		},
	)

	it.for([
		{ scope: "documents:read offline_access", expected: true },
		{ scope: "documents:read", expected: false },
	])(
		"tells whether the client stays connected for $scope",
		async ({ scope, expected }, { expect }) => {
			mockClientName("Claude Code")
			const wrapper = await mountConsent(
				`?client_id=client1&scope=${encodeURIComponent(scope)}`,
			)

			expect(wrapper.text().includes(t("oauth.consent.stay-connected"))).toBe(
				expected,
			)
		},
	)

	it.for([
		{
			name: "a website",
			input: "https://claude.ai/api/mcp/auth_callback",
			expected: "https://claude.ai",
		},
		{
			name: "a program on this computer",
			input: "http://127.0.0.1:53682/callback",
			expected: "http://127.0.0.1:53682",
		},
		{
			name: "a desktop app",
			input: "cursor://anysphere.cursor-mcp/oauth/callback",
			expected: "cursor://anysphere.cursor-mcp",
		},
		{
			name: "a desktop app without a host",
			input: "com.example.app:/callback",
			expected: "com.example.app:/callback",
		},
	])(
		"shows where the access goes for $name",
		async ({ input, expected }, { expect }) => {
			mockClientName("Claude Code")
			const wrapper = await mountConsent(
				`?client_id=client1&redirect_uri=${encodeURIComponent(input)}`,
			)

			expect(wrapper.text()).toContain(
				t("oauth.consent.redirect", { address: expected }),
			)
		},
	)

	it.for([
		{ name: "no address", input: "" },
		{ name: "an unreadable address", input: "&redirect_uri=wibble" },
	])("still offers the decision with $name", async ({ input }, { expect }) => {
		mockClientName("Claude Code")
		const wrapper = await mountConsent(`?client_id=client1${input}`)

		expect(wrapper.text()).not.toContain("://")
		expect(findButtonByText(wrapper, t("oauth.consent.deny")).exists()).toBe(
			true,
		)
	})

	it("approves, saves the choices and only then returns to the client", async ({
		expect,
	}) => {
		mockClientName("Claude Code")
		const steps: string[] = []
		mockLeave((url) => steps.push(url))
		const decisions = mockDecision(() => {
			steps.push("approve")

			return { url: CALLBACK }
		})
		const updates = mockEndpoint("PUT", CLIENT_URL, () => {
			steps.push("save")

			return {}
		})
		const wrapper = await mountConsent()

		await pickAccess(
			wrapper,
			0,
			t("settings.mcp.permissions.levels.write.title"),
		)
		await findButtonByText(wrapper, t("oauth.consent.approve")).trigger("click")
		await settleMutations()
		await settleMutations()

		expect(steps).toEqual(["approve", "save", CALLBACK])
		expect(decisions[0]?.body).toMatchObject({ accept: true })
		expect(updates[0]?.body).toEqual({ permissions: MCP_PRESETS.write })
	})

	it("stays open when the choices cannot be saved", async ({ expect }) => {
		mockClientName("Claude Code")
		const leave = mockLeave()
		mockDecision(() => ({ url: CALLBACK }))
		mockEndpoint("PUT", CLIENT_URL, () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountConsent()
		const permissionsLocked = () =>
			!!accessDropdowns(wrapper)[0]?.element.closest("[inert]")

		await findButtonByText(wrapper, t("oauth.consent.approve")).trigger("click")
		expect.soft(permissionsLocked()).toBe(true)

		await settleMutations()
		await settleMutations()

		expect.soft(permissionsLocked()).toBe(false)
		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("oauth.consent.errors.save-failed.title") },
		])
		expect.soft(leave).toHaveBeenCalledTimes(0)
		expect
			.soft(
				findButtonByText(wrapper, t("oauth.consent.retry")).attributes(
					"disabled",
				),
			)
			.toBeUndefined()
		expect.soft(wrapper.text()).not.toContain(t("oauth.consent.deny"))
	})

	it("saves again without a second approval on a retry", async ({ expect }) => {
		mockClientName("Claude Code")
		const leave = mockLeave()
		const decisions = mockDecision(() => ({ url: CALLBACK }))
		let failing = true
		const updates = mockEndpoint("PUT", CLIENT_URL, () => {
			if (failing) {
				throw createError({ status: 500 })
			}

			return {}
		})
		const wrapper = await mountConsent()
		await findButtonByText(wrapper, t("oauth.consent.approve")).trigger("click")
		await settleMutations()
		await settleMutations()

		failing = false
		await findButtonByText(wrapper, t("oauth.consent.retry")).trigger("click")
		await settleMutations()
		await settleMutations()

		expect(decisions).toHaveLength(1)
		expect(updates).toHaveLength(2)
		expect(leave).toHaveBeenCalledTimes(1)
		expect(leave).toHaveBeenCalledWith(CALLBACK)
	})

	it("carries a denial to the server too", async ({ expect }) => {
		mockClientName("Claude Code")
		const leave = mockLeave()
		const updates = mockEndpoint("PUT", CLIENT_URL, () => ({}))
		const decisions = mockDecision(() => ({
			url: "https://client.test/callback?error=access_denied",
		}))
		const wrapper = await mountConsent()

		await findButtonByText(wrapper, t("oauth.consent.deny")).trigger("click")
		await settleMutations()

		expect(decisions).toHaveLength(1)
		expect(decisions[0]?.body).toMatchObject({ accept: false })
		expect(updates).toHaveLength(0)
		expect(leave).toHaveBeenCalledWith(
			"https://client.test/callback?error=access_denied",
		)
	})

	it("reports a decision the server answers without a redirect", async ({
		expect,
	}) => {
		mockClientName("Claude Code")
		mockDecision(() => ({}))
		const wrapper = await mountConsent()

		await findButtonByText(wrapper, t("oauth.consent.approve")).trigger("click")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)

		// the buttons come back so the user can try the other answer
		expect(
			findButtonByText(wrapper, t("oauth.consent.approve")).attributes(
				"disabled",
			),
		).toBeUndefined()
	})

	it("reports a denial the server refused", async ({ expect }) => {
		mockClientName("Claude Code")
		mockDecision(() => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountConsent()

		await findButtonByText(wrapper, t("oauth.consent.deny")).trigger("click")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
		expect(
			findButtonByText(wrapper, t("oauth.consent.deny")).attributes("disabled"),
		).toBeUndefined()
	})

	it("reports a decision the server refused", async ({ expect }) => {
		mockClientName("Claude Code")
		mockDecision(() => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountConsent()

		await findButtonByText(wrapper, t("oauth.consent.approve")).trigger("click")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
		expect(
			findButtonByText(wrapper, t("oauth.consent.deny")).attributes("disabled"),
		).toBeUndefined()
	})
})

// stands in for the navigation that leaves the app
function mockLeave(onLeave: (url: string) => void = () => undefined) {
	return vi.spyOn(window.location, "href", "set").mockImplementation(onLeave)
}

// pageMiddleware is the guard definePageMeta attached to the page's
// route, the way the router would run it before rendering
function pageMiddleware() {
	const route = useRouter()
		.getRoutes()
		.find((r) => r.name === "oauth-consent")
	const middleware = route?.meta.middleware

	if (typeof middleware !== "function") {
		throw new Error("the oauth-consent page registers no inline middleware")
	}

	return middleware as RouteMiddleware
}
