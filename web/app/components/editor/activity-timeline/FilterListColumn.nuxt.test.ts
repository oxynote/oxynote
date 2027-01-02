import { mountSuspended } from "@nuxt/test-utils/runtime"
import { beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	makeXid,
	seedQueryData,
} from "~/composables/api/test-helpers"
import { findButtonByText, t } from "~/components/test-helpers"
import FilterListColumn from "./FilterListColumn.vue"
import {
	type ActivityTimelineFilters,
	defaultActivityTimelineFilters,
} from "./filters"

const DOCUMENT_ID = makeXid("doc")
const MAIN_ID = makeXid("main")
const DRAFT_ID = makeXid("draft")

// the editor store and the query cache are shared
describe("<FilterListColumn>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		useEditorStore().updateActiveDocumentId(DOCUMENT_ID)
		seedQueryData(
			["documents", DOCUMENT_ID, "branches"],
			[
				{ branchId: MAIN_ID, default: true },
				{ branchId: DRAFT_ID, default: false },
			],
		)
	})

	it.for([
		{
			label: "editor.activity-timeline.filters.thread.options.detached",
			expected: { threadStatus: "detached" },
		},
		{
			label: "general.branch-labels.draft-short",
			expected: { branchId: DRAFT_ID },
		},
		{
			label: "editor.activity-timeline.filters.origin.options.mcp",
			expected: { origin: "mcp" },
		},
	])("filters by the clicked $label row", async (testCase, { expect }) => {
		const wrapper = await mountColumn()
		await findButtonByText(wrapper, t(testCase.label)).trigger("click")

		expect(wrapper.emitted("update:modelValue")).toEqual([
			[{ ...defaultActivityTimelineFilters(), ...testCase.expected }],
		])
	})

	it("replaces the active row of the same group", async ({ expect }) => {
		const wrapper = await mountColumn({ threadStatus: "open" })
		await findButtonByText(
			wrapper,
			t("editor.activity-timeline.filters.thread.options.resolved"),
		).trigger("click")

		expect(wrapper.emitted("update:modelValue")).toEqual([
			[{ ...defaultActivityTimelineFilters(), threadStatus: "resolved" }],
		])
	})

	it("clears the filter when its row is clicked again", async ({ expect }) => {
		const wrapper = await mountColumn({ branchId: MAIN_ID })
		const row = findButtonByText(wrapper, t("general.branch-labels.main-short"))
		const pressed = row.attributes("aria-pressed")
		await row.trigger("click")

		expect(pressed).toBe("true")
		expect(wrapper.emitted("update:modelValue")).toEqual([
			[defaultActivityTimelineFilters()],
		])
	})

	it("marks only the active row with a check", async ({ expect }) => {
		const wrapper = await mountColumn({ threadStatus: "open" })

		const checked = wrapper
			.findAll("button")
			.filter((row) => row.findAll(".iconify").length === 2)
			.map((row) => row.text())
		expect(checked).toEqual([
			t("editor.activity-timeline.filters.thread.options.open"),
		])
	})

	it("lists the main branch before the draft", async ({ expect }) => {
		seedQueryData(
			["documents", DOCUMENT_ID, "branches"],
			[
				{ branchId: DRAFT_ID, default: false },
				{ branchId: MAIN_ID, default: true },
			],
		)
		const wrapper = await mountColumn()

		expect(
			wrapper.text().indexOf(t("general.branch-labels.main-short")),
		).toBeLessThan(
			wrapper.text().indexOf(t("general.branch-labels.draft-short")),
		)
	})

	it("leaves out a branch that is still being created", async ({ expect }) => {
		seedQueryData(
			["documents", DOCUMENT_ID, "branches"],
			[
				{ branchId: MAIN_ID, default: true },
				{ branchId: `${DRAFT_ID}x`, default: false },
			],
		)
		const wrapper = await mountColumn()

		expect(wrapper.text()).toContain(t("general.branch-labels.main-short"))
		expect(wrapper.text()).not.toContain(t("general.branch-labels.draft-short"))
	})
})

function mountColumn(filters: Partial<ActivityTimelineFilters> = {}) {
	return mountSuspended(FilterListColumn, {
		props: { modelValue: { ...defaultActivityTimelineFilters(), ...filters } },
	})
}
