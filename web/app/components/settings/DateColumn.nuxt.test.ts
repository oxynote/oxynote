import { mountSuspended } from "@nuxt/test-utils/runtime"
import { describe, it } from "vitest"
import { runInApp } from "~/composables/api/test-helpers"
import DateColumn from "./DateColumn.vue"

const LABEL = "Column under test"
const DATE = "2026-03-14T12:00:00Z"

describe("<DateColumn>", () => {
	it.for([
		{ name: "an ISO string", date: () => DATE },
		{ name: "a Date", date: () => new Date(DATE) },
	])(
		"shows the label above the short date when given $name",
		async ({ date }, { expect }) => {
			const wrapper = await mountSuspended(DateColumn, {
				props: { label: LABEL, date: date() },
			})

			expect(wrapper.findAll("span").map((line) => line.text())).toEqual([
				LABEL,
				shortDate(DATE),
			])
		},
	)

	it.for([
		{ name: "no date", date: undefined },
		{ name: "a null date", date: null },
	])("shows the label alone when given $name", async ({ date }, { expect }) => {
		const wrapper = await mountSuspended(DateColumn, {
			props: { label: LABEL, date: date },
		})

		expect(wrapper.findAll("span").map((line) => line.text())).toEqual([LABEL])
	})

	it("shows the fallback in place of a missing date", async ({ expect }) => {
		const wrapper = await mountSuspended(DateColumn, {
			props: { label: LABEL, date: null, fallback: "Never" },
		})

		expect(wrapper.findAll("span").map((line) => line.text())).toEqual([
			LABEL,
			"Never",
		])
	})
})

function shortDate(date: string) {
	return runInApp(() => useNuxtApp().$i18n.d(new Date(date), "short"))
}
