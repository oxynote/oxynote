import { flushPromises } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockDeferredEndpoint,
	mockEndpoint,
	readQueryData,
	runInApp,
	seedQueryData,
} from "./test-helpers"
import useAccessAPI from "./useAccessAPI"

const RESOURCES_URL = "/api/access/resources"
// the list is cached per role, and the tests sign in as a member
const RESOURCES_KEY = ["access", "resources", false]

describe("useAccessAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(() => {
		clearQueryCache()
		seedRole("member")
	})

	afterEach(disposeMockEndpoints)

	describe("fetchResourceManagers", () => {
		it("fetches who manages each resource", async ({ expect }) => {
			const resources = makeResources({ tags: true })
			const calls = mockEndpoint("GET", RESOURCES_URL, () => resources)
			const api = makeAccessAPI()
			const result = await api.fetchResourceManagers.refresh()

			expect(result.data).toEqual(resources)
			expect(calls).toHaveLength(1)
		})

		it("fetches the list again when the role changes", async ({ expect }) => {
			const calls = mockEndpoint("GET", RESOURCES_URL, () => makeResources())
			const api = makeAccessAPI()
			await api.fetchResourceManagers.refresh()

			seedRole("owner")
			await flushPromises()

			expect(calls).toHaveLength(2)
		})
	})

	describe("updateResourceManagers", () => {
		it("shows the new managers before the server answers and reads the list again", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const put = mockDeferredEndpoint("PUT", `${RESOURCES_URL}/tags`)
			const api = await makeLoadedAccessAPI()
			const managers: AccessSubject[] = [{ type: "group", id: "g1" }]

			const pending = api.updateResourceManagers.mutateAsync({
				resource: "tags",
				req: { managers },
			})
			await put.reached

			expect(readTags()?.managers).toEqual(managers)
			expect(put.calls).toEqual([{ query: {}, body: { managers } }])

			put.resolve(null)
			await pending
			await flushPromises()

			expect.soft(resourceCalls).toHaveLength(2)
		})

		it("restores the managers and rejects when the request fails", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources({ tags: true }),
			)
			const updateCalls = mockEndpoint("PUT", `${RESOURCES_URL}/tags`, () => {
				throw createError({ status: 500 })
			})
			const api = await makeLoadedAccessAPI()

			await expect(
				api.updateResourceManagers.mutateAsync({
					resource: "tags",
					req: { managers: [] },
				}),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(readTags()?.managers).toEqual([{ type: "user", id: "u1" }])
			expect.soft(updateCalls).toHaveLength(1)
			expect.soft(resourceCalls).toHaveLength(1)
		})

		it("reads the list again only once the last of two saves is done", async ({
			expect,
		}) => {
			const resourceCalls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources(),
			)
			const tags = mockDeferredEndpoint("PUT", `${RESOURCES_URL}/tags`)
			const variables = mockDeferredEndpoint(
				"PUT",
				`${RESOURCES_URL}/variables`,
			)
			const api = await makeLoadedAccessAPI()
			const first = api.updateResourceManagers.mutateAsync({
				resource: "tags",
				req: { managers: [{ type: "group", id: "g1" }] },
			})
			const second = api.updateResourceManagers.mutateAsync({
				resource: "variables",
				req: { managers: [{ type: "group", id: "g2" }] },
			})
			await Promise.all([tags.reached, variables.reached])

			tags.resolve(null)
			await first
			await flushPromises()

			expect(resourceCalls).toHaveLength(1)
			expect(readTags()?.managers).toEqual([{ type: "group", id: "g1" }])

			variables.resolve(null)
			await second
			await flushPromises()

			expect.soft(resourceCalls).toHaveLength(2)
		})
	})

	describe("canManage", () => {
		it("reports a member managing only the resources they may edit", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", RESOURCES_URL, () =>
				makeResources({ variables: true }),
			)
			const api = makeAccessAPI()
			await api.fetchResourceManagers.refresh()

			expect(calls).toHaveLength(1)
			expect.soft(api.canManage("tags").value).toBe(false)
			expect.soft(api.canManage("variables").value).toBe(true)
			expect.soft(api.canManage("data-sources").value).toBe(false)
		})

		it("reports an owner managing every resource whatever the list says", async ({
			expect,
		}) => {
			seedRole("owner")
			const calls = mockEndpoint("GET", RESOURCES_URL, () => makeResources())
			const api = makeAccessAPI()
			await api.fetchResourceManagers.refresh()

			expect(calls).toHaveLength(1)
			expect.soft(api.canManage("tags").value).toBe(true)
			expect.soft(api.canManage("variables").value).toBe(true)
			expect.soft(api.canManage("data-sources").value).toBe(true)
		})

		it("reports every resource managed before the request resolves", async ({
			expect,
		}) => {
			const { calls, reached } = mockDeferredEndpoint("GET", RESOURCES_URL)
			const api = makeAccessAPI()
			await reached

			expect(calls).toHaveLength(1)
			expect.soft(api.canManage("tags").value).toBe(true)
			expect.soft(api.canManage("variables").value).toBe(true)
			expect.soft(api.canManage("data-sources").value).toBe(true)
		})

		it("reports every resource managed when the request fails", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", RESOURCES_URL, () => {
				throw createError({ status: 500 })
			})
			const api = makeAccessAPI()
			await api.fetchResourceManagers.refresh()

			// ofetch retries a failed GET once
			expect(calls).toHaveLength(2)
			expect(api.fetchResourceManagers.error.value).not.toBeNull()
			expect.soft(api.canManage("tags").value).toBe(true)
			expect.soft(api.canManage("variables").value).toBe(true)
			expect.soft(api.canManage("data-sources").value).toBe(true)
		})
	})
})

function readTags() {
	return (readQueryData(RESOURCES_KEY) as ResourceManagers[] | undefined)?.find(
		(r) => r.resource === "tags",
	)
}

function makeAccessAPI() {
	return runInApp(() => useAccessAPI())
}

// the list loads as the composable starts, so a test waits for it before
// it changes anything
async function makeLoadedAccessAPI() {
	const api = makeAccessAPI()
	await api.fetchResourceManagers.refresh()

	return api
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
