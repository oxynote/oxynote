import { describe, it } from "vitest"
import { wholeSearch } from "./dialect"

describe("wholeSearch", () => {
	it.for([
		{ name: "an empty search", input: "  ", expected: [] },
		{ name: "a search", input: " reque users ", expected: ["reque users"] },
	])("gives $name as one term", ({ input, expected }, { expect }) => {
		expect(wholeSearch(input)).toEqual(expected)
	})
})
