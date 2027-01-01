import type { VueWrapper } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import McpClientUpdateAction from "./McpClientUpdateAction.vue"
import {
	accessDropdowns,
	makeMCPClient,
	MCP_TOOLS,
	pickAccess,
} from "./test-helpers"
import {
	clearTeleportedOverlays,
	findButtonByText,
	mountWithFrozenClock,
	raisedToasts,
	settleActionSubmit,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const CLIENT_URL = "/api/mcp-clients/client1"

// the query cache and the vue-sonner module mock are app-wide singletons,
// the option lists are teleported into the shared <body>, and the submit is
// driven by the global fake timers
describe("<McpClientUpdateAction>", { concurrent: false }, () => {
	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedQueryData(["mcp", "tools"], MCP_TOOLS)
		seedQueryData(["mcp", "clients"], [])
		mockEndpoint("GET", "/api/mcp-clients/self", () => [])
	})

	afterEach(() => {
		vi.useRealTimers()
		disposeMockEndpoints()
	})

	it.for([
		{ name: "the user's name", client: { name: "Laptop" }, expected: "Laptop" },
		{ name: "the registered name", client: {}, expected: "Claude Code" },
		{ name: "nothing", client: { registeredName: null }, expected: "" },
	])("starts the name from $name", async ({ client, expected }, { expect }) => {
		const wrapper = await mountAction(client)

		expect(nameInput(wrapper).element.value).toBe(expected)
	})

	it("shows the name the client registered with", async ({ expect }) => {
		const wrapper = await mountAction({ name: "Laptop" })

		expect(wrapper.text()).toContain(
			t("settings.action-modals.mcp-client-update.registered-as", {
				name: "Claude Code",
			}),
		)
	})

	it("saves the new name and permissions and closes", async ({ expect }) => {
		const updates = mockEndpoint("PUT", CLIENT_URL, () => ({}))
		const wrapper = await mountAction()

		await nameInput(wrapper).setValue(" Laptop ")
		await pickAccess(
			wrapper,
			0,
			t("settings.mcp.permissions.levels.read.title"),
		)
		await submit(wrapper)

		expect(updates).toHaveLength(1)
		expect(updates[0]?.body).toEqual({
			name: "Laptop",
			permissions: MCP_PRESETS.read,
		})
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "success",
				title: t(
					"settings.action-modals.mcp-client-update.success-message.title",
					{ name: "Laptop" },
				),
			},
		])
	})

	it.for([
		{ name: "an unchanged name", client: {} },
		{ name: "a name the client never had", client: { registeredName: null } },
	])("sends no name for $name", async ({ client }, { expect }) => {
		const updates = mockEndpoint("PUT", CLIENT_URL, () => ({}))
		const wrapper = await mountAction(client)
		await submit(wrapper)

		expect(updates[0]?.body).toEqual({ permissions: MCP_PRESETS.write })
	})

	it("refuses to empty the name", async ({ expect }) => {
		const updates = mockEndpoint("PUT", CLIENT_URL, () => ({}))
		const wrapper = await mountAction()

		await nameInput(wrapper).setValue(" ")
		await submit(wrapper)

		expect(updates).toHaveLength(0)
		expect.soft(wrapper.find("[data-slot='form-message']").text()).not.toBe("")
		expect.soft(wrapper.emitted("close")).toBeUndefined()
	})

	it("warns and stays open when the update fails", async ({ expect }) => {
		mockEndpoint("PUT", CLIENT_URL, () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountAction()
		await submit(wrapper)

		expect(raisedToasts()).toMatchObject([
			{
				type: "error",
				title: t(
					"settings.action-modals.mcp-client-update.error-message.title",
					{ name: "Claude Code" },
				),
			},
		])
		expect(wrapper.emitted("close")).toBeUndefined()
	})

	it("locks the permissions only while they are saved", async ({ expect }) => {
		const wrapper = await mountAction()
		const locked: boolean[] = []
		mockEndpoint("PUT", CLIENT_URL, () => {
			locked.push(permissionsLocked(wrapper))
			throw createError({ status: 500 })
		})
		await submit(wrapper)

		expect(locked).toEqual([true])
		expect(permissionsLocked(wrapper)).toBe(false)
	})

	it("closes without a request when cancelled", async ({ expect }) => {
		const updates = mockEndpoint("PUT", CLIENT_URL, () => ({}))
		const wrapper = await mountAction()
		await findButtonByText(
			wrapper,
			t("settings.action-modals.mcp-client-update.cancel-button"),
		).trigger("click")

		expect(updates).toHaveLength(0)
		expect(wrapper.emitted("close")).toHaveLength(1)
	})
})

function mountAction(client: Partial<MCPClient> = {}) {
	return mountWithFrozenClock(McpClientUpdateAction, {
		props: { client: makeMCPClient(client) },
	})
}

function nameInput(wrapper: VueWrapper) {
	return wrapper.get<HTMLInputElement>("input[type='text']")
}

function permissionsLocked(wrapper: VueWrapper) {
	return !!accessDropdowns(wrapper)[0]?.element.closest("[inert]")
}

async function submit(wrapper: VueWrapper) {
	await wrapper.get("form").trigger("submit")
	await settleActionSubmit()
}
