import { mountSuspended } from "@nuxt/test-utils/runtime"
import { enableAutoUnmount } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import McpPermissionsField from "./McpPermissionsField.vue"
import {
	accessDropdowns,
	MCP_TOOLS,
	openAccessDropdown,
	pickAccess,
} from "./test-helpers"
import {
	clearTeleportedOverlays,
	findButtonByText,
	settleMutations,
	t,
} from "../../test-helpers"

const LEVEL = 0
const DOCUMENTS = 1
const TAGS = 2
const DATA_SOURCES = 5

const MIXED: MCPPermissions = {
	documents: "write",
	tags: "write",
	variables: "read",
	hooks: "read",
	dataSources: "off",
}

// the query cache is app-wide, and the option lists are teleported into the
// shared <body>
describe("<McpPermissionsField>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		seedQueryData(["mcp", "tools"], MCP_TOOLS)
		seedQueryData(["mcp", "clients"], [])
	})

	afterEach(disposeMockEndpoints)

	it.for([
		{ level: "read", input: MCP_PRESETS.read },
		{ level: "write", input: MCP_PRESETS.write },
		{ level: "custom", input: MIXED },
	])(
		"names and describes the $level level",
		async ({ level, input }, { expect }) => {
			const wrapper = await mountField(input)

			expect(accessDropdowns(wrapper)[LEVEL]?.text()).toBe(
				t(`settings.mcp.permissions.levels.${level}.title`),
			)
			expect(wrapper.text()).toContain(
				t(`settings.mcp.permissions.levels.${level}.description`),
			)
		},
	)

	it("offers read and write, but never custom", async ({ expect }) => {
		const wrapper = await mountField(MIXED)
		const options = await openAccessDropdown(wrapper, LEVEL)

		expect(
			options.map((o) =>
				o.querySelector(".text-popover-foreground")?.textContent.trim(),
			),
		).toEqual([
			t("settings.mcp.permissions.levels.read.title"),
			t("settings.mcp.permissions.levels.write.title"),
		])
	})

	it("sets every category when a level is picked", async ({ expect }) => {
		const wrapper = await mountField(MIXED)
		await pickAccess(
			wrapper,
			LEVEL,
			t("settings.mcp.permissions.levels.write.title"),
		)

		expect(wrapper.emitted("update:modelValue")).toEqual([[MCP_PRESETS.write]])
	})

	it("keeps the categories folded and sums up a mix", async ({ expect }) => {
		const wrapper = await mountField(MIXED)

		expect(accessDropdowns(wrapper)).toHaveLength(1)
		expect(wrapper.text()).toContain(
			[
				t("settings.mcp.permissions.summary.write", { count: 2 }),
				t("settings.mcp.permissions.summary.read", { count: 2 }),
				t("settings.mcp.permissions.summary.off", { count: 1 }),
			].join(", "),
		)
	})

	it("shows no summary when the level says it all", async ({ expect }) => {
		const wrapper = await mountField(MCP_PRESETS.read)

		expect(wrapper.text()).not.toContain(
			t("settings.mcp.permissions.summary.read", { count: 5 }),
		)
	})

	it("counts the tools each category allows", async ({ expect }) => {
		const wrapper = await mountUnfolded(MIXED)

		expect
			.soft(categoryButton(wrapper, "documents").text())
			.toContain(t("settings.mcp.permissions.tool-count.all", { total: 2 }))
		expect
			.soft(categoryButton(wrapper, "dataSources").text())
			.toContain(t("settings.mcp.permissions.tool-count.none"))
	})

	it("counts only the read tools of a read category", async ({ expect }) => {
		const wrapper = await mountUnfolded(MCP_PRESETS.read)

		expect(categoryButton(wrapper, "tags").text()).toContain(
			t("settings.mcp.permissions.tool-count.some", { count: 1, total: 3 }),
		)
	})

	it("lists a category's tools by what they need", async ({ expect }) => {
		const wrapper = await mountUnfolded(MCP_PRESETS.read)
		await categoryButton(wrapper, "tags").trigger("click")

		expect(wrapper.findAll("li").map((li) => li.text())).toEqual([
			"List tags",
			"Create tag",
			"Delete tag",
		])
		expect(wrapper.text()).toContain(
			t("settings.mcp.permissions.tools.write-not-allowed"),
		)
	})

	it("shows the categories without counts when the tools cannot be read", async ({
		expect,
	}) => {
		clearQueryCache()
		seedQueryData(["mcp", "clients"], [])
		mockEndpoint("GET", "/api/mcp-tools", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountUnfolded(MCP_PRESETS.read)

		expect(categoryButton(wrapper, "tags").text()).toBe(
			t("settings.mcp.permissions.categories.tags"),
		)
	})

	it("changes one category", async ({ expect }) => {
		const wrapper = await mountUnfolded(MCP_PRESETS.write)
		await pickAccess(wrapper, TAGS, t("settings.mcp.permissions.access.read"))

		expect(wrapper.emitted("update:modelValue")).toEqual([
			[{ ...MCP_PRESETS.write, tags: "read" }],
		])
	})

	it("turns data sources off", async ({ expect }) => {
		const wrapper = await mountUnfolded(MCP_PRESETS.write)
		await pickAccess(
			wrapper,
			DATA_SOURCES,
			t("settings.mcp.permissions.access.off"),
		)

		expect(wrapper.emitted("update:modelValue")).toEqual([
			[{ ...MCP_PRESETS.write, dataSources: "off" }],
		])
	})

	it("lowers the categories that depend on documents", async ({ expect }) => {
		const wrapper = await mountUnfolded(MIXED)
		await pickAccess(
			wrapper,
			DOCUMENTS,
			t("settings.mcp.permissions.access.read"),
		)

		expect(wrapper.emitted("update:modelValue")).toEqual([
			[{ ...MCP_PRESETS.read, dataSources: "off" }],
		])
	})

	it("blocks writing tags, with the reason, while documents are read only", async ({
		expect,
	}) => {
		const wrapper = await mountUnfolded(MCP_PRESETS.read)
		const options = await openAccessDropdown(wrapper, TAGS)

		expect(
			options.map((option) => option.hasAttribute("data-disabled")),
		).toEqual([false, true])
		expect(options[1]?.textContent).toContain(
			t("settings.mcp.permissions.needs-document-write"),
		)
	})
})

async function mountField(permissions: MCPPermissions) {
	const wrapper = await mountSuspended(McpPermissionsField, {
		props: { modelValue: permissions },
	})
	await settleMutations()

	return wrapper
}

async function mountUnfolded(permissions: MCPPermissions) {
	const wrapper = await mountField(permissions)
	await findButtonByText(
		wrapper,
		t("settings.mcp.permissions.tool-access-label"),
	).trigger("click")

	return wrapper
}

// the button that unfolds the category's tools
function categoryButton(
	wrapper: Awaited<ReturnType<typeof mountField>>,
	category: MCPCategory,
) {
	return findButtonByText(
		wrapper,
		t(`settings.mcp.permissions.categories.${category}`),
	)
}
