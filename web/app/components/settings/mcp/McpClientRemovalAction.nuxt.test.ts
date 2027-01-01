import type { VueWrapper } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import McpClientRemovalAction from "./McpClientRemovalAction.vue"
import { makeMCPClient } from "./test-helpers"
import {
	findButtonByText,
	mountWithFrozenClock,
	raisedToasts,
	settleActionSubmit,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const CONSENT_URL =
	"http://test.local/auth-realtime/api/auth/oauth2/delete-consent"

// the query cache and the vue-sonner module mock are app-wide singletons,
// and the submit is driven by the global fake timers
describe("<McpClientRemovalAction>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedQueryData(["mcp", "tools"], [])
		seedQueryData(["mcp", "clients"], [])
		mockEndpoint("GET", "/api/mcp-clients/self", () => [])
	})

	afterEach(() => {
		vi.useRealTimers()
		disposeMockEndpoints()
	})

	it.for([
		{
			name: "the user's name",
			client: { name: "Laptop" },
			expected: (): string => "Laptop",
		},
		{
			name: "the registered name",
			client: {},
			expected: (): string => "Claude Code",
		},
		{
			name: "a placeholder",
			client: { registeredName: null },
			expected: (): string => t("settings.mcp.unknown-client"),
		},
	])("calls the client by $name", async ({ client, expected }, { expect }) => {
		const wrapper = await mountAction(client)

		expect(wrapper.text()).toContain(
			t("settings.action-modals.mcp-client-removal.description", {
				name: expected(),
			}),
		)
	})

	it("deletes the approval and closes once confirmed", async ({ expect }) => {
		const removals = mockEndpoint("POST", CONSENT_URL, () => ({}))
		const wrapper = await mountAction()
		await confirm(wrapper)

		expect(removals).toHaveLength(1)
		expect(removals[0]?.body).toEqual({ id: "consent1" })
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "success",
				title: t(
					"settings.action-modals.mcp-client-removal.success-message.title",
					{ name: "Claude Code" },
				),
			},
		])
	})

	it("warns and stays open when the removal fails", async ({ expect }) => {
		mockEndpoint("POST", CONSENT_URL, () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountAction()
		await confirm(wrapper)

		expect(raisedToasts()).toMatchObject([
			{
				type: "error",
				title: t(
					"settings.action-modals.mcp-client-removal.error-message.title",
					{ name: "Claude Code" },
				),
			},
		])
		expect(wrapper.emitted("close")).toBeUndefined()
	})

	it("closes without removing anything when cancelled", async ({ expect }) => {
		const removals = mockEndpoint("POST", CONSENT_URL, () => ({}))
		const wrapper = await mountAction()
		await findButtonByText(
			wrapper,
			t("settings.action-modals.mcp-client-removal.cancel-button"),
		).trigger("click")

		expect(removals).toHaveLength(0)
		expect(wrapper.emitted("close")).toHaveLength(1)
	})
})

function mountAction(client: Partial<MCPClient> = {}) {
	return mountWithFrozenClock(McpClientRemovalAction, {
		props: { client: makeMCPClient(client) },
	})
}

async function confirm(wrapper: VueWrapper) {
	await findButtonByText(
		wrapper,
		t("settings.action-modals.mcp-client-removal.submit-button"),
	).trigger("click")
	await settleActionSubmit()
}
