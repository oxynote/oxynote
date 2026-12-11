import { flushPromises } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockDeferredEndpoint,
	mockEndpoint,
	mockUploadEndpoint,
	readQueryData,
	runInApp,
	seedQueryData,
} from "./test-helpers"
import useAccessAPI from "./useAccessAPI"
import useAccessGroupAPI from "./useAccessGroupAPI"

const RESOURCES_URL = "/api/access/resources"
const GROUPS_URL = "/api/access-groups"
const GROUP_URL = "/api/access-groups/g1"
const GROUPS_KEY = ["access", "groups"]

describe("useAccessGroupAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(() => {
		clearQueryCache()
		seedRole("member")
	})

	afterEach(disposeMockEndpoints)

	describe("fetchAccessGroups", () => {
		it("fetches the groups of the workspace", async ({ expect }) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groups = [makeGroup()]
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => groups)
			const api = makeAccessAPI()

			const result = await api.fetchAccessGroups.refresh()

			expect(result.data).toEqual(groups)
			expect.soft(groupCalls).toHaveLength(1)
			expect.soft(resourceCalls).toHaveLength(1)
		})
	})

	describe("createAccessGroup", () => {
		it("creates a group, returns it and reads the groups again", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const created = makeGroup()
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [created])
			const createCalls = mockEndpoint("POST", GROUPS_URL, () => created)
			const api = await makeLoadedAccessAPI()

			const result = await api.createAccessGroup.mutateAsync({
				name: "Platform",
			})
			await flushPromises()

			expect(result).toEqual(created)
			expect
				.soft(createCalls)
				.toEqual([{ query: {}, body: { name: "Platform" } }])
			expect.soft(groupCalls).toHaveLength(2)
			expect.soft(resourceCalls).toHaveLength(1)
		})

		it("rejects when the request fails", async ({ expect }) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [])
			const createCalls = mockEndpoint("POST", GROUPS_URL, () => {
				throw createError({ status: 409 })
			})
			const api = await makeLoadedAccessAPI()

			await expect(
				api.createAccessGroup.mutateAsync({ name: "Platform" }),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(createCalls).toHaveLength(1)
			expect.soft(groupCalls).toHaveLength(2)
			expect.soft(resourceCalls).toHaveLength(1)
		})
	})

	describe("updateAccessGroup", () => {
		it("shows the new name before the server answers and reads the groups again", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [makeGroup()])
			const put = mockDeferredEndpoint("PUT", GROUP_URL)
			const api = await makeLoadedAccessAPI()

			const pending = api.updateAccessGroup.mutateAsync({
				id: "g1",
				req: { name: "Payments" },
			})
			await put.reached

			expect(readGroups()).toEqual([{ ...makeGroup(), name: "Payments" }])
			expect(put.calls).toEqual([{ query: {}, body: { name: "Payments" } }])

			put.resolve(null)
			await pending
			await flushPromises()

			expect.soft(groupCalls).toHaveLength(2)
			expect.soft(resourceCalls).toHaveLength(1)
		})

		it("restores the name and rejects when the request fails", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [makeGroup()])
			const updateCalls = mockEndpoint("PUT", GROUP_URL, () => {
				throw createError({ status: 409 })
			})
			const api = await makeLoadedAccessAPI()

			await expect(
				api.updateAccessGroup.mutateAsync({
					id: "g1",
					req: { name: "Payments" },
				}),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(readGroups()).toEqual([makeGroup()])
			expect.soft(updateCalls).toHaveLength(1)
			expect.soft(groupCalls).toHaveLength(1)
			expect.soft(resourceCalls).toHaveLength(1)
		})
	})

	describe("updateAccessGroupMembers", () => {
		it("shows the new members before the server answers and reads the groups again", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [makeGroup()])
			const put = mockDeferredEndpoint("PUT", `${GROUP_URL}/members`)
			const api = await makeLoadedAccessAPI()

			const pending = api.updateAccessGroupMembers.mutateAsync({
				id: "g1",
				req: { userIds: ["u1", "u2"] },
			})
			await put.reached

			expect(readGroups()).toEqual([{ ...makeGroup(), userIds: ["u1", "u2"] }])
			expect(put.calls).toEqual([
				{ query: {}, body: { userIds: ["u1", "u2"] } },
			])

			put.resolve(null)
			await pending
			await flushPromises()

			expect.soft(groupCalls).toHaveLength(2)
			expect.soft(resourceCalls).toHaveLength(1)
		})

		it("restores the members and rejects when the request fails", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [makeGroup()])
			const updateCalls = mockEndpoint("PUT", `${GROUP_URL}/members`, () => {
				throw createError({ status: 500 })
			})
			const api = await makeLoadedAccessAPI()

			await expect(
				api.updateAccessGroupMembers.mutateAsync({
					id: "g1",
					req: { userIds: [] },
				}),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(readGroups()).toEqual([makeGroup()])
			expect.soft(updateCalls).toHaveLength(1)
			expect.soft(groupCalls).toHaveLength(1)
			expect.soft(resourceCalls).toHaveLength(1)
		})

		it("reads the groups again only once the last of two saves is done", async ({
			expect,
		}) => {
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [makeGroup()])
			mockEndpoint("GET", RESOURCES_URL, () => makeResources())
			const answers: ((value: unknown) => void)[] = []
			let bothReached: () => void = () => undefined
			const reached = new Promise<void>((resolve) => {
				bothReached = resolve
			})
			mockEndpoint(
				"PUT",
				`${GROUP_URL}/members`,
				() =>
					new Promise((resolve) => {
						answers.push(resolve)

						if (answers.length === 2) {
							bothReached()
						}
					}),
			)
			const api = await makeLoadedAccessAPI()
			const first = api.updateAccessGroupMembers.mutateAsync({
				id: "g1",
				req: { userIds: ["u1", "u2"] },
			})
			const second = api.updateAccessGroupMembers.mutateAsync({
				id: "g1",
				req: { userIds: ["u1", "u2", "u3"] },
			})
			await reached

			answers[0]?.(null)
			await first
			await flushPromises()

			expect(groupCalls).toHaveLength(1)
			expect(readGroups()?.[0]?.userIds).toEqual(["u1", "u2", "u3"])

			answers[1]?.(null)
			await second
			await flushPromises()

			expect.soft(groupCalls).toHaveLength(2)
		})
	})

	describe("uploadAccessGroupImage", () => {
		it("uploads the picture, returns where it is stored and reads the groups again", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [makeGroup()])
			const uploadCalls = mockUploadEndpoint(
				`${GROUP_URL}/image`,
				`${GROUP_URL}/image?v=1`,
			)
			const api = await makeLoadedAccessAPI()
			const location = await api.uploadAccessGroupImage.mutateAsync({
				id: "g1",
				file: new File(["png"], "team.png", { type: "image/png" }),
			})
			await flushPromises()

			expect.soft(location).toBe(`${GROUP_URL}/image?v=1`)
			expect.soft(uploadCalls).toEqual([{ fieldNames: ["image"] }])
			expect.soft(groupCalls).toHaveLength(2)
			expect.soft(resourceCalls).toHaveLength(1)
		})

		it("rejects an answer without the picture's address and reads the groups again", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [makeGroup()])
			const uploadCalls = mockUploadEndpoint(`${GROUP_URL}/image`)
			const api = await makeLoadedAccessAPI()

			await expect(
				api.uploadAccessGroupImage.mutateAsync({
					id: "g1",
					file: new File(["png"], "team.png", { type: "image/png" }),
				}),
			).rejects.toThrow("missing location header")
			await flushPromises()

			expect.soft(uploadCalls).toHaveLength(1)
			expect.soft(groupCalls).toHaveLength(2)
			expect.soft(resourceCalls).toHaveLength(1)
		})
	})

	describe("deleteAccessGroup", () => {
		it("deletes a group and reads the groups and the managers again", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [])
			const deleteCalls = mockEndpoint("DELETE", GROUP_URL, () => null)
			const api = await makeLoadedAccessAPI()

			await api.deleteAccessGroup.mutateAsync("g1")
			await flushPromises()

			expect.soft(deleteCalls).toHaveLength(1)
			expect.soft(groupCalls).toHaveLength(2)
			expect.soft(resourceCalls).toHaveLength(2)
		})
	})
})

function readGroups() {
	return readQueryData(GROUPS_KEY) as AccessGroup[] | undefined
}

function makeAccessAPI() {
	return runInApp(() => ({ ...useAccessAPI(), ...useAccessGroupAPI() }))
}

// the managers stay loaded beside the groups, so a test can see which
// of the two lists a change reads again
async function makeLoadedAccessAPI() {
	const api = makeAccessAPI()
	await Promise.all([
		api.fetchResourceManagers.refresh(),
		api.fetchAccessGroups.refresh(),
	])

	return api
}

function makeGroup(): AccessGroup {
	return {
		id: "g1",
		organizationId: "o1",
		name: "Platform",
		image: null,
		userIds: ["u1"],
		createdAt: "2026-11-14T00:00:00Z",
		updatedAt: "2026-11-14T00:00:00Z",
	}
}

// the role comes from the signed-in user's own entry in the member list
function seedRole(role: Role) {
	seedQueryData(["auth", "session"], {
		data: { user: { id: "u1" } },
		error: null,
	})
	seedQueryData(["auth", "organization"], {
		data: { members: [{ userId: "u1", role: role }] },
		error: null,
	})
}

function makeResources(
	canEdit: Partial<Record<AccessResource, boolean>> = {},
): ResourceManagers[] {
	return (["tags", "variables", "data-sources"] as const).map((resource) => ({
		resource: resource,
		managers: canEdit[resource] ? [{ type: "user", id: "u1" }] : [],
		canEdit: canEdit[resource] ?? false,
	}))
}
