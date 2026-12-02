import { describe, it } from "vitest"
import { isReleaseVersion } from "./version"

describe("isReleaseVersion", () => {
	it.for([
		{ input: "0.11.0", expected: true },
		{ input: "12.3.45", expected: true },
		{ input: "dev", expected: false },
		{ input: "", expected: false },
		{ input: "v0.11.0", expected: false },
		{ input: "0.11", expected: false },
		{ input: "0.12.0-rc.1", expected: false },
	])("returns $expected for $input", ({ input, expected }, { expect }) => {
		expect(isReleaseVersion(input)).toBe(expected)
	})
})
