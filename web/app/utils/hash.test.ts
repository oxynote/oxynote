import { describe, it } from "vitest"
import { fnv1a } from "./hash"

describe("fnv1a", () => {
	it.for([
		{ input: "", expected: 0x811c9dc5 },
		{ input: "a", expected: 0xe40c292c },
		{ input: "foobar", expected: 0xbf9cf968 },
	])(
		"hashes $input to the published FNV-1a value",
		({ input, expected }, { expect }) => {
			expect(fnv1a(input)).toBe(expected)
		},
	)
})
