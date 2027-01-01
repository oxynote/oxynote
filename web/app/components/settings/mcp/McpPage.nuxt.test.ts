import { mountSuspended } from "@nuxt/test-utils/runtime"
import type { VueWrapper } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	runInApp,
	seedQueryData,
} from "~/composables/api/test-helpers"
import SettingsDateColumn from "../DateColumn.vue"
import McpPage from "./McpPage.vue"
import { makeMCPClient } from "./test-helpers"
import {
	clearTeleportedOverlays,
	findButtonByText,
	menuItem,
	settleMutations,
	stubViewportMatches,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares, and the menus are teleported into the
// shared <body>
describe("<McpPage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedQueryData(["mcp", "tools"], [])
	})

	afterEach(disposeMockEndpoints)

	it("shows the server url the client has to be pointed at", async ({
		expect,
	}) => {
		const wrapper = await mountPage([])

		expect(wrapper.text()).toContain(t("settings.mcp.endpoint-label"))
		expect(wrapper.find("code").text()).toContain("/api/mcp")
	})

	it("says nothing is authorized yet when the list is empty", async ({
		expect,
	}) => {
		const wrapper = await mountPage([])

		expect(wrapper.text()).toContain(t("settings.mcp.no-clients"))
		expect(optionButtons(wrapper)).toHaveLength(0)
	})

	it("shows no client list when it cannot be read", async ({ expect }) => {
		mockEndpoint("GET", "/api/mcp-clients/self", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSuspended(McpPage)
		await settleMutations()

		expect(wrapper.text()).not.toContain(t("settings.mcp.clients-label"))
		expect(wrapper.text()).not.toContain(t("settings.mcp.no-clients"))
	})

	it("counts the authorized clients in the heading", async ({ expect }) => {
		const wrapper = await mountPage([
			makeMCPClient(),
			makeMCPClient({ id: "client2" }),
		])

		expect(wrapper.get("h3").text()).toBe(`${t("settings.mcp.clients-label")}2`)
		expect(optionButtons(wrapper)).toHaveLength(2)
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
	])("calls a client by $name", async ({ client, expected }, { expect }) => {
		const wrapper = await mountPage([makeMCPClient(client)])

		expect(wrapper.get(".truncate.text-sm").text()).toBe(expected())
	})

	it.for([
		{ level: "read", permissions: MCP_PRESETS.read },
		{ level: "write", permissions: MCP_PRESETS.write },
		{
			level: "custom",
			permissions: { ...MCP_PRESETS.write, dataSources: "off" as const },
		},
	])(
		"shows the $level level under the name",
		async ({ level, permissions }, { expect }) => {
			const wrapper = await mountPage([makeMCPClient({ permissions })])

			expect(
				wrapper.get(".truncate.text-2sm.text-muted-foreground").text(),
			).toBe(t(`settings.mcp.permissions.levels.${level}.title`))
		},
	)

	it("shows when a client was last used and authorized on a wide screen", async ({
		expect,
	}) => {
		stubViewportMatches(true)
		const client = makeMCPClient({ lastUsedAt: "2026-02-03T00:00:00Z" })
		const wrapper = await mountPage([client])

		expect(dateColumns(wrapper)).toEqual([
			[t("settings.mcp.last-used-label"), shortDate("2026-02-03T00:00:00Z")],
			[t("settings.mcp.authorized-label"), shortDate(client.authorizedAt)],
		])
	})

	it("says so when a client was never used", async ({ expect }) => {
		stubViewportMatches(true)
		const wrapper = await mountPage([makeMCPClient()])

		expect(dateColumns(wrapper)[0]).toEqual([
			t("settings.mcp.last-used-label"),
			t("settings.mcp.never-used"),
		])
	})

	it("leaves the dates out on a narrow screen", async ({ expect }) => {
		stubViewportMatches(false)
		const wrapper = await mountPage([makeMCPClient()])

		expect.soft(optionButtons(wrapper)).toHaveLength(1)
		expect.soft(dateColumns(wrapper)).toHaveLength(0)
	})

	it.for([
		{ option: "update", event: "mcp-client-update" },
		{ option: "remove", event: "mcp-client-removal" },
	])(
		"asks for the client's $option from its menu",
		async ({ option, event }, { expect }) => {
			const client = makeMCPClient()
			const wrapper = await mountPage([client])

			await optionButtons(wrapper)[0]?.trigger("click")
			menuItem(t(`settings.mcp.options.${option}`)).click()
			await nextTick()

			expect(wrapper.emitted(event)).toEqual([[client]])
		},
	)

	it("puts the server url on the clipboard and says so on the button", async ({
		expect,
	}) => {
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue(undefined)

		const wrapper = await mountPage([])
		await findButtonByText(
			wrapper,
			t("settings.mcp.copy-button-screen-reader-hint"),
		).trigger("click")
		await settleMutations()

		expect(writeText).toHaveBeenCalledTimes(1)
		expect(writeText).toHaveBeenCalledWith(expect.stringContaining("/api/mcp"))
		expect(copyButton(wrapper).text()).toBe(t("settings.mcp.copied"))
		expect(toast.custom).toHaveBeenCalledTimes(0)
	})
})

async function mountPage(clients: MCPClient[]) {
	seedQueryData(["mcp", "clients"], clients)
	const wrapper = await mountSuspended(McpPage)
	await settleMutations()

	return wrapper
}

// each client row holds exactly one menu button
function optionButtons(wrapper: VueWrapper) {
	return wrapper.findAll("[data-slot='dropdown-menu-trigger']")
}

function dateColumns(wrapper: VueWrapper) {
	return wrapper
		.findAllComponents(SettingsDateColumn)
		.map((column) => column.findAll("span").map((line) => line.text()))
}

// the copy button is the one inside the server url box
function copyButton(wrapper: VueWrapper) {
	return wrapper.get("code + button")
}

function shortDate(date: string) {
	return runInApp(() => useNuxtApp().$i18n.d(new Date(date), "short"))
}
