import { mountSuspended } from "@nuxt/test-utils/runtime"
import { enableAutoUnmount, type VueWrapper } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { clearQueryCache } from "~/composables/api/test-helpers"
import {
	findButtonByText,
	stubViewportMatches,
	t,
} from "~/components/test-helpers"
import ActivityTimeline from "./ActivityTimeline.vue"
import FilterListColumn from "./FilterListColumn.vue"

// the frozen clock, the viewport stub and the query cache are shared
describe("<ActivityTimeline>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		useEditorStore().updateActiveDocumentId(null)
		vi.useFakeTimers({
			toFake: ["Date"],
			now: new Date(2026, 10, 13, 12),
		})
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	it("groups the rows by day, newest first", async ({ expect }) => {
		const wrapper = await mountSuspended(ActivityTimeline)

		expect(dayLabels(wrapper)).toEqual([
			t("editor.activity-timeline.days.today", { date: "November 13" }),
			t("editor.activity-timeline.days.yesterday", { date: "November 12" }),
			"Tuesday, November 10",
			"Saturday, November 7",
			"Monday, November 2",
			"Saturday, October 24",
		])
		expect(wrapper.findAll("[data-slot='skeleton']").length).toBeGreaterThan(0)
	})

	it("reverses the days when the oldest come first", async ({ expect }) => {
		const wrapper = await mountSuspended(ActivityTimeline)
		await findButtonByText(
			wrapper,
			t("editor.activity-timeline.filters.newest-first"),
		).trigger("click")

		expect(dayLabels(wrapper)).toEqual([
			"Saturday, October 24",
			"Monday, November 2",
			"Saturday, November 7",
			"Tuesday, November 10",
			t("editor.activity-timeline.days.yesterday", { date: "November 12" }),
			t("editor.activity-timeline.days.today", { date: "November 13" }),
		])
	})

	it("offers to clear a filter picked in the column", async ({ expect }) => {
		const wrapper = await mountSuspended(ActivityTimeline)
		const clear = t("editor.activity-timeline.filters.clear")
		const before = wrapper.text()
		await findButtonByText(
			wrapper,
			t("editor.activity-timeline.filters.origin.options.mcp"),
		).trigger("click")

		expect(before).not.toContain(clear)
		expect(wrapper.text()).toContain(clear)
	})

	it.for([
		{
			name: "the column on a wide screen",
			input: true,
			expected: { column: true, sheet: false },
		},
		{
			name: "the sheet on a narrow screen",
			input: false,
			expected: { column: false, sheet: true },
		},
	])("offers $name", async ({ input, expected }, { expect }) => {
		stubViewportMatches(input)
		const wrapper = await mountSuspended(ActivityTimeline, {
			attachTo: document.body,
		})

		expect({
			column: wrapper.findComponent(FilterListColumn).isVisible(),
			sheet: wrapper
				.text()
				.includes(t("editor.activity-timeline.filters.more")),
		}).toEqual(expected)
	})
})

function dayLabels(wrapper: VueWrapper) {
	return wrapper.findAll("section section h3.pl-10").map((h) => h.text())
}
