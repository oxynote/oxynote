import { describe, it } from "vitest"
import { isTeamNameTaken } from "./team"

describe("team", () => {
	describe("isTeamNameTaken", () => {
		it.for([
			{
				name: "reports a 409 with the duplicate name code",
				input: {
					statusCode: 409,
					data: { code: ACCESS_GROUP_DUPLICATE_NAME_CODE },
				},
				expected: true,
			},
			{
				name: "ignores a 409 with another code",
				input: { statusCode: 409, data: { code: "access_group.last_admin" } },
				expected: false,
			},
			{
				name: "ignores another status with the duplicate name code",
				input: {
					statusCode: 400,
					data: { code: ACCESS_GROUP_DUPLICATE_NAME_CODE },
				},
				expected: false,
			},
			{
				name: "ignores a 409 without data",
				input: { statusCode: 409, data: null },
				expected: false,
			},
			{ name: "ignores a missing error", input: null, expected: false },
		])("$name", ({ input, expected }, { expect }) => {
			expect(isTeamNameTaken(input)).toBe(expected)
		})
	})
})
