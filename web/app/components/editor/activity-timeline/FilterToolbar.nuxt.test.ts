import { CalendarDate, getLocalTimeZone } from "@internationalized/date"
import { mountSuspended } from "@nuxt/test-utils/runtime"
import {
	enableAutoUnmount,
	flushPromises,
	type VueWrapper,
} from "@vue/test-utils"
import { afterEach, beforeEach, describe, it } from "vitest"
import CalendarInput from "~/components/CalendarInput.vue"
import { clearQueryCache } from "~/composables/api/test-helpers"
import {
	emitFrom,
	findButtonByText,
	menuItem,
	seedAuthOrganization,
	stubViewportMatches,
	t,
	teleportedButton,
} from "~/components/test-helpers"
import FilterToolbar from "./FilterToolbar.vue"
import {
	type ActivityTimelineFilters,
	defaultActivityTimelineFilters,
} from "./filters"

const PAST_DATE = new CalendarDate(2020, 11, 12)
const LATER_PAST_DATE = new CalendarDate(2020, 11, 20)

// the query cache, the viewport stub and the teleport target are shared
describe("<FilterToolbar>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		useEditorStore().updateActiveDocumentId(null)
		seedAuthOrganization({
			members: [
				{ userId: "u1", user: { name: "Ada", image: null } },
				{ userId: "u2", user: { name: "Linus", image: null } },
			],
		})
	})

	it("shows each filter's default and no way to clear them", async ({
		expect,
	}) => {
		const wrapper = await mountToolbar()

		expect(wrapper.text()).toContain(
			t("editor.activity-timeline.filters.type.any"),
		)
		expect(wrapper.text()).toContain(
			t("editor.activity-timeline.filters.person.any"),
		)
		expect(wrapper.text()).toContain(
			t("editor.activity-timeline.filters.date.any"),
		)
		expect(wrapper.text()).not.toContain(
			t("editor.activity-timeline.filters.clear"),
		)
	})

	it("adds a type and keeps the menu open for the next one", async ({
		expect,
	}) => {
		const wrapper = await mountToolbar({ types: ["content"] })
		await openFilter(wrapper, "type")
		const label = t("editor.activity-timeline.filters.type.options.review")
		menuItem(label).click()
		await flushPromises()

		expect(lastFilters(wrapper).types).toEqual(["content", "review"])
		expect(menuItem(label).getAttribute("aria-checked")).toBe("true")
		expect(
			menuItem(label).closest("[role=menu]")?.getAttribute("data-state"),
		).toBe("open")
	})

	it("removes a type that is already selected", async ({ expect }) => {
		const wrapper = await mountToolbar({ types: ["content", "review"] })
		await openFilter(wrapper, "type")
		menuItem(t("editor.activity-timeline.filters.type.options.content")).click()
		await nextTick()

		expect(lastFilters(wrapper).types).toEqual(["review"])
	})

	it("counts the types once more than two are selected", async ({ expect }) => {
		const wrapper = await mountToolbar({ types: ["content", "review", "tags"] })

		expect(wrapper.text()).toContain(
			t("editor.activity-timeline.filters.type.count", { count: 3 }),
		)
	})

	it("filters by a member of the workspace", async ({ expect }) => {
		const wrapper = await mountToolbar()
		await openFilter(wrapper, "person")
		menuItem("Linus").click()
		await nextTick()

		expect(lastFilters(wrapper).personId).toBe("u2")
		expect(wrapper.text()).toContain("Linus")
	})

	it("goes back to anyone", async ({ expect }) => {
		const wrapper = await mountToolbar({ personId: "u1" })
		await openFilter(wrapper, "person")
		menuItem(t("editor.activity-timeline.filters.person.any")).click()
		await nextTick()

		expect(lastFilters(wrapper).personId).toBeNull()
	})

	it("moves both dates when the start is picked past the end", async ({
		expect,
	}) => {
		const wrapper = await mountToolbar({ to: PAST_DATE })
		await openFilter(wrapper, "date")
		emitFrom(wrapper, CalendarInput, "update:modelValue", LATER_PAST_DATE)
		await nextTick()

		expect(lastFilters(wrapper).from).toEqual(LATER_PAST_DATE)
		expect(lastFilters(wrapper).to).toEqual(LATER_PAST_DATE)
	})

	it.for<{
		name: string
		key: string
		input: Partial<ActivityTimelineFilters>
	}>([
		{ name: "only a start", key: "since", input: { from: PAST_DATE } },
		{ name: "only an end", key: "until", input: { to: PAST_DATE } },
	])(
		"shows the date with its year for $name in a past year",
		async (testCase, { expect }) => {
			const wrapper = await mountToolbar(testCase.input)

			expect(wrapper.text()).toContain(
				t(`editor.activity-timeline.filters.date.${testCase.key}`, {
					date: shortDate(PAST_DATE),
				}),
			)
		},
	)

	it("shows both ends of a date range", async ({ expect }) => {
		const wrapper = await mountToolbar({ from: PAST_DATE, to: LATER_PAST_DATE })

		expect(wrapper.text()).toContain(
			t("editor.activity-timeline.filters.date.range", {
				from: shortDate(PAST_DATE),
				to: shortDate(LATER_PAST_DATE),
			}),
		)
	})

	it("clears every filter and keeps the order", async ({ expect }) => {
		const wrapper = await mountToolbar({ personId: "u1", origin: "mcp" })
		await findButtonByText(
			wrapper,
			t("editor.activity-timeline.filters.clear"),
		).trigger("click")

		expect(lastFilters(wrapper)).toEqual(defaultActivityTimelineFilters())
		expect(wrapper.emitted("update:newestFirst")).toBeUndefined()
	})

	it("switches to the oldest first", async ({ expect }) => {
		const wrapper = await mountToolbar()
		await findButtonByText(
			wrapper,
			t("editor.activity-timeline.filters.newest-first"),
		).trigger("click")

		expect(wrapper.emitted("update:newestFirst")).toEqual([[false]])
		expect(wrapper.text()).toContain(
			t("editor.activity-timeline.filters.oldest-first"),
		)
	})

	it("sets a filter from the sheet", async ({ expect }) => {
		stubViewportMatches(false)
		const wrapper = await mountToolbar()
		await findButtonByText(
			wrapper,
			t("editor.activity-timeline.filters.more"),
		).trigger("click")
		teleportedButton(
			t("editor.activity-timeline.filters.origin.options.assistant"),
		).click()
		await nextTick()

		expect(lastFilters(wrapper).origin).toBe("assistant")
		expect(document.body.textContent).toContain(
			t("editor.activity-timeline.filters.more-title"),
		)
	})
})

async function mountToolbar(filters: Partial<ActivityTimelineFilters> = {}) {
	const wrapper = await mountSuspended(FilterToolbar, {
		props: {
			filters: { ...defaultActivityTimelineFilters(), ...filters },
			newestFirst: true,
			"onUpdate:filters": (next: ActivityTimelineFilters) =>
				wrapper.setProps({ filters: next }),
			"onUpdate:newestFirst": (next: boolean) =>
				wrapper.setProps({ newestFirst: next }),
		},
	})

	return wrapper
}

async function openFilter(
	wrapper: VueWrapper,
	filter: "type" | "person" | "date",
) {
	await findButtonByText(
		wrapper,
		t(`editor.activity-timeline.filters.${filter}.label`),
	).trigger("click")
	await nextTick()
}

function lastFilters(wrapper: VueWrapper): ActivityTimelineFilters {
	return wrapper
		.emitted("update:filters")
		?.at(-1)?.[0] as ActivityTimelineFilters
}

function shortDate(date: CalendarDate) {
	return useNuxtApp().$i18n.d(date.toDate(getLocalTimeZone()), "short")
}
