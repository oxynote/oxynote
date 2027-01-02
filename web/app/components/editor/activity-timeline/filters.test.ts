import { CalendarDate } from "@internationalized/date"
import { describe, it } from "vitest"
import {
	type ActivityTimelineFilters,
	defaultActivityTimelineFilters,
	hasActivityTimelineFilters,
} from "./filters"

const DATE = new CalendarDate(2026, 11, 12)

describe("hasActivityTimelineFilters", () => {
	it("reports no filter for the defaults", ({ expect }) => {
		expect(hasActivityTimelineFilters(defaultActivityTimelineFilters())).toBe(
			false,
		)
	})

	it.for<{ name: string; input: Partial<ActivityTimelineFilters> }>([
		{ name: "types", input: { types: ["tags"] } },
		{ name: "person", input: { personId: "u1" } },
		{ name: "from", input: { from: DATE } },
		{ name: "to", input: { to: DATE } },
		{ name: "thread status", input: { threadStatus: "open" } },
		{ name: "branch", input: { branchId: "b1" } },
		{ name: "origin", input: { origin: "mcp" } },
	])("reports a filter when only $name is set", ({ input }, { expect }) => {
		expect(
			hasActivityTimelineFilters({
				...defaultActivityTimelineFilters(),
				...input,
			}),
		).toBe(true)
	})
})
