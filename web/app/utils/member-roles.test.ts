import { describe, it } from "vitest"
import { isRole } from "./member-roles"

describe("isRole", () => {
	it.for([
		{ name: "owner", input: "owner", expected: true },
		{ name: "member", input: "member", expected: true },
		{ name: "a built-in better-auth role", input: "admin", expected: false },
		{ name: "an empty string", input: "", expected: false },
		{ name: "a value that is not a string", input: 1, expected: false },
	])("answers $expected for $name", ({ input, expected }, { expect }) => {
		expect(isRole(input)).toBe(expected)
	})
})
