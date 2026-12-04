import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
} from "~/composables/api/test-helpers"
import type { McpRevocationTarget } from "./mcp"
import McpRevocationAction from "./McpRevocationAction.vue"
import {
	findButtonByText,
	mountUnderDialogRoot,
	settleMutations,
	t,
} from "../../test-helpers"

const AUTH_REALTIME_BASE = "http://test.local/auth-realtime/api/auth"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const CLIENT: McpRevocationTarget = {
	id: "consent1",
	name: "Claude Code",
}

function mountAction(client: McpRevocationTarget = CLIENT) {
	return mountUnderDialogRoot(McpRevocationAction, {
		props: { client },
	})
}

describe("<McpRevocationAction>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		vi.useFakeTimers()
	})

	afterEach(() => {
		vi.useRealTimers()
		disposeMockEndpoints()
	})

	it("names the client in the confirmation prompt", async ({ expect }) => {
		const wrapper = await mountAction()

		expect(wrapper.text()).toContain("Claude Code")
	})

	it("revokes the client and closes once confirmed", async ({ expect }) => {
		const calls = mockEndpoint(
			"POST",
			`${AUTH_REALTIME_BASE}/oauth2/delete-consent`,
			() => ({}),
		)
		mockEndpoint("GET", `${AUTH_REALTIME_BASE}/oauth2/get-consents`, () => [])
		const wrapper = await mountAction()

		await findButtonByText(
			wrapper,
			t("settings.action-modals.mcp-revocation.submit-button"),
		).trigger("click")
		await vi.advanceTimersByTimeAsync(300)
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(calls[0]?.body).toEqual({ id: CLIENT.id })
		expect(toast.custom).toHaveBeenCalledTimes(1)
		expect(wrapper.emitted("close")).toHaveLength(1)
	})

	it("shows a spinner and disables both buttons while revoking", async ({
		expect,
	}) => {
		mockEndpoint(
			"POST",
			`${AUTH_REALTIME_BASE}/oauth2/delete-consent`,
			() => ({}),
		)
		mockEndpoint("GET", `${AUTH_REALTIME_BASE}/oauth2/get-consents`, () => [])
		const wrapper = await mountAction()

		await findButtonByText(
			wrapper,
			t("settings.action-modals.mcp-revocation.submit-button"),
		).trigger("click")
		await nextTick()

		expect(wrapper.find(".iconify").exists()).toBe(true)
		expect(
			findButtonByText(
				wrapper,
				t("settings.action-modals.mcp-revocation.submit-button"),
			).attributes("disabled"),
		).toBeDefined()
		expect(
			findButtonByText(
				wrapper,
				t("settings.action-modals.mcp-revocation.cancel-button"),
			).attributes("disabled"),
		).toBeDefined()
	})

	it("warns and stays open when the revocation fails", async ({ expect }) => {
		mockEndpoint("POST", `${AUTH_REALTIME_BASE}/oauth2/delete-consent`, () => {
			throw createError({ status: 500 })
		})
		mockEndpoint("GET", `${AUTH_REALTIME_BASE}/oauth2/get-consents`, () => [
			{
				id: CLIENT.id,
				clientId: "client1",
				scopes: ["documents:read"],
				createdAt: "2026-01-02T00:00:00Z",
			},
		])
		const wrapper = await mountAction()

		await findButtonByText(
			wrapper,
			t("settings.action-modals.mcp-revocation.submit-button"),
		).trigger("click")
		await vi.advanceTimersByTimeAsync(300)
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
		expect(wrapper.emitted("close")).toBeUndefined()
	})

	it("closes without revoking when cancelled", async ({ expect }) => {
		const calls = mockEndpoint(
			"POST",
			`${AUTH_REALTIME_BASE}/oauth2/delete-consent`,
			() => ({}),
		)
		const wrapper = await mountAction()

		await findButtonByText(
			wrapper,
			t("settings.action-modals.mcp-revocation.cancel-button"),
		).trigger("click")

		expect(calls).toHaveLength(0)
		expect(wrapper.emitted("close")).toHaveLength(1)
	})
})
