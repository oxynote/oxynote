import { mountSuspended } from "@nuxt/test-utils/runtime"
import { beforeEach, describe, it } from "vitest"
import { defineComponent, h } from "vue"
import {
	clearQueryCache,
	seedQueryData,
} from "../../composables/api/test-helpers"
import { seedAuthOrganization, seedAuthSession, t } from "../test-helpers"
import { useSettingsSubjects } from "./subject"

describe("subject", { concurrent: false }, () => {
	// the suites share the app-wide query cache, so they cannot interleave
	beforeEach(() => {
		clearQueryCache()
		seedAuthSession({ id: "u1" })
		seedAuthOrganization({
			id: "o1",
			members: [
				makeMember("u1", "ada", "owner", "https://img.test/ada.png"),
				makeMember("u2", "jonas", "member"),
			],
		})
		seedQueryData(["access", "resources", true], [])
		seedQueryData(
			["access", "groups"],
			[
				makeGroup("g1", "Platform", ["u1"]),
				// "gone" left the workspace
				makeGroup("g2", "On-call", ["u1", "u2", "gone"]),
			],
		)
	})

	describe("useSettingsSubjects", () => {
		it("lists the workspace's people", async ({ expect }) => {
			const subjects = await mountSubjects()

			expect(subjects.people.value).toEqual([
				{
					type: "user",
					id: "u1",
					name: "ada",
					description: "ada@oxynote.test",
					image: "https://img.test/ada.png",
				},
				{
					type: "user",
					id: "u2",
					name: "jonas",
					description: "jonas@oxynote.test",
					image: undefined,
				},
			])
		})

		it("lists the workspace's teams with the number of people still in the workspace", async ({
			expect,
		}) => {
			const subjects = await mountSubjects()

			expect(subjects.teams.value).toEqual([
				{
					type: "group",
					id: "g1",
					name: "Platform",
					description: t(
						"settings.workspace.editors.team-description",
						{ count: 1 },
						1,
					),
				},
				{
					type: "group",
					id: "g2",
					name: "On-call",
					description: t(
						"settings.workspace.editors.team-description",
						{ count: 2 },
						2,
					),
				},
			])
		})

		it("resolves subjects in their order and skips unknown ones", async ({
			expect,
		}) => {
			const subjects = await mountSubjects()

			const resolved = subjects.resolve([
				{ type: "user", id: "u2" },
				{ type: "group", id: "gone" },
				{ type: "group", id: "g1" },
				{ type: "user", id: "gone" },
			])

			expect(resolved.map((s) => `${s.type}:${s.id}`)).toEqual([
				"user:u2",
				"group:g1",
			])
		})
	})
})

// the composables need a component instance for useI18n, so each test
// mounts a small host and keeps what it returned
async function mountSubjects() {
	let subjects!: ReturnType<typeof useSettingsSubjects>

	await mountSuspended(
		defineComponent({
			setup() {
				subjects = useSettingsSubjects()

				return () => h("div")
			},
		}),
	)

	return subjects
}

function makeMember(userId: string, name: string, role: Role, image?: string) {
	return {
		id: `m-${userId}`,
		organizationId: "o1",
		userId: userId,
		role: role,
		createdAt: new Date("2026-11-14T00:00:00Z"),
		user: { name: name, email: `${name}@oxynote.test`, image: image },
	}
}

function makeGroup(id: string, name: string, userIds: string[]): AccessGroup {
	return {
		id: id,
		organizationId: "o1",
		name: name,
		userIds: userIds,
		createdAt: "2026-11-14T00:00:00Z",
		updatedAt: "2026-11-14T00:00:00Z",
	}
}
