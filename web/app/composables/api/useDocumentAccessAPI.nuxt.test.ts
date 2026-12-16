import { flushPromises } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockDeferredEndpoint,
	mockEndpoint,
	readQueryData,
	runInApp,
} from "./test-helpers"
import useDocumentAPI from "./useDocumentAPI"
import useDocumentAccessAPI from "./useDocumentAccessAPI"

const DOC_ID = "d1"
const RULES_URL = `/api/documents/${DOC_ID}/access/rules`
const OTHER_DOC_ID = "d2"
const OTHER_RULES_URL = `/api/documents/${OTHER_DOC_ID}/access/rules`
const RULES_KEY = ["documents", DOC_ID, "access", "rules"]
const TREE_URL = "/api/documents/tree"
const MAINTAINERS_URL = `/api/documents/${DOC_ID}/maintainers`
const GROUPS_URL = "/api/access-groups"

describe("useDocumentAccessAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(clearQueryCache)

	afterEach(disposeMockEndpoints)

	describe("useFetchDocumentAccessRules", { concurrent: false }, () => {
		it("fetches the rules and gives a document without grants an empty list", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				grants: null,
			}))
			const query = runInApp(() =>
				useDocumentAccessAPI().useFetchDocumentAccessRules(DOC_ID, true),
			)
			await query.refresh()

			expect.soft(query.data.value).toEqual({ ...makeRules(), grants: [] })
			expect.soft(calls).toHaveLength(1)
		})

		it.for([
			{ name: "fetches nothing while it is turned off", id: DOC_ID, on: false },
			{ name: "fetches nothing without a page", id: null, on: true },
		])("$name", async ({ id, on }, { expect }) => {
			const calls = mockEndpoint("GET", RULES_URL, () => makeRules())
			const query = runInApp(() =>
				useDocumentAccessAPI().useFetchDocumentAccessRules(id, on),
			)
			await flushPromises()

			expect.soft(query.data.value).toBeUndefined()
			expect.soft(calls).toHaveLength(0)
		})

		it("returns no rules when asked to read without a document", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", RULES_URL, () => makeRules())
			const query = runInApp(() =>
				useDocumentAccessAPI().useFetchDocumentAccessRules(null, true),
			)
			const result = await query.refresh()

			expect.soft(result.data).toBeNull()
			expect.soft(calls).toHaveLength(0)
		})
	})

	describe("updateDocumentAccessRules", { concurrent: false }, () => {
		it("shows the new rules as the document's own before the server answers, then reads again", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				inherited: true,
				sourceDocumentId: "p1",
			}))
			const treeCalls = mockEndpoint("GET", TREE_URL, () => [])
			const maintainerCalls = mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const put = mockDeferredEndpoint("PUT", RULES_URL)
			const api = await makeWatchedAPI()
			const req = { everyone: "viewer" as const, grants: [makeGrant("u2")] }

			const pending = api.updateDocumentAccessRules.mutateAsync({
				docId: DOC_ID,
				req: req,
			})
			await put.reached

			expect(readQueryData(RULES_KEY)).toEqual({
				...makeRules(),
				...req,
				sourceDocumentId: DOC_ID,
				inherited: false,
			})
			expect(put.calls).toEqual([{ query: {}, body: req }])

			put.resolve(null)
			await pending
			await flushPromises()

			expect.soft(rulesCalls).toHaveLength(2)
			expect.soft(treeCalls).toHaveLength(2)
			expect.soft(maintainerCalls).toHaveLength(2)
		})

		it("keeps a save that took the reader's own access", async ({ expect }) => {
			mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", TREE_URL, () => [])
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = await makeWatchedAPI()
			// the reader can no longer read the rules once the save lands
			mockEndpoint("GET", RULES_URL, () => {
				throw createError({ status: 404 })
			})

			await expect(
				api.updateDocumentAccessRules.mutateAsync({
					docId: DOC_ID,
					req: { everyone: "hidden", grants: [makeGrant("u1", true)] },
				}),
			).resolves.toBeUndefined()

			expect(updates).toHaveLength(1)
		})

		it("restores the rules and rejects when the request fails", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", TREE_URL, () => [])
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const putCalls = mockEndpoint("PUT", RULES_URL, () => {
				throw createError({ status: 400 })
			})
			const api = await makeWatchedAPI()

			await expect(
				api.updateDocumentAccessRules.mutateAsync({
					docId: DOC_ID,
					req: { everyone: "hidden", grants: [] },
				}),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(readQueryData(RULES_KEY)).toEqual(makeRules())
			expect.soft(putCalls).toHaveLength(1)
			expect.soft(rulesCalls).toHaveLength(1)
		})

		it("reads the rules again only once the last of two saves is done", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", TREE_URL, () => [])
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const answers: ((value: unknown) => void)[] = []
			let bothReached: () => void = () => undefined
			const reached = new Promise<void>((resolve) => {
				bothReached = resolve
			})
			const putCalls = mockEndpoint(
				"PUT",
				RULES_URL,
				() =>
					new Promise((resolve) => {
						answers.push(resolve)
						if (answers.length === 2) {
							bothReached()
						}
					}),
			)
			const api = await makeWatchedAPI()
			const first = api.updateDocumentAccessRules.mutateAsync({
				docId: DOC_ID,
				req: { everyone: "viewer", grants: [makeGrant("u1")] },
			})
			const second = api.updateDocumentAccessRules.mutateAsync({
				docId: DOC_ID,
				req: { everyone: "hidden", grants: [makeGrant("u1")] },
			})
			await reached

			answers[0]?.(null)
			await first
			await flushPromises()

			expect(rulesCalls).toHaveLength(1)
			expect((readQueryData(RULES_KEY) as DocumentAccessRules).everyone).toBe(
				"hidden",
			)

			answers[1]?.(null)
			await second
			await flushPromises()

			expect.soft(rulesCalls).toHaveLength(2)
			expect.soft(putCalls).toHaveLength(2)
		})
	})

	describe("refetchDocumentAccessRules", { concurrent: false }, () => {
		it("reads the rules of the document again", async ({ expect }) => {
			const calls = mockEndpoint("GET", RULES_URL, () => makeRules())
			const otherCalls = mockEndpoint("GET", OTHER_RULES_URL, () => makeRules())
			const api = await makeCachedAPI()

			await api.refetchDocumentAccessRules(DOC_ID)

			expect.soft(calls).toHaveLength(2)
			expect.soft(otherCalls).toHaveLength(1)
		})

		it("reads the rules of every document again, and nothing else", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", RULES_URL, () => makeRules())
			const otherCalls = mockEndpoint("GET", OTHER_RULES_URL, () => makeRules())
			const maintainerCalls = mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const api = await makeCachedAPI()
			await runInApp(() =>
				useDocumentAPI().useFetchDocumentMaintainersByDocId(DOC_ID),
			).refresh()

			await api.refetchDocumentAccessRules(null)

			expect.soft(calls).toHaveLength(2)
			expect.soft(otherCalls).toHaveLength(2)
			expect.soft(maintainerCalls).toHaveLength(1)
		})

		it("leaves the rules alone while a change is being saved", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", OTHER_RULES_URL, () => makeRules())
			const put = mockDeferredEndpoint("PUT", RULES_URL)
			const api = await makeCachedAPI()
			const pending = runInApp(() =>
				useDocumentAccessAPI(),
			).updateDocumentAccessRules.mutateAsync({
				docId: DOC_ID,
				req: { everyone: "viewer", grants: [makeGrant("u1")] },
			})
			await put.reached

			await api.refetchDocumentAccessRules(DOC_ID)

			expect(calls).toHaveLength(1)
			mockEndpoint("GET", TREE_URL, () => [])
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			put.resolve(null)
			await pending
		})
	})

	describe("resetDocumentAccessRules", { concurrent: false }, () => {
		it("makes the document inherit and reads the rules again", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => makeRules())
			const treeCalls = mockEndpoint("GET", TREE_URL, () => [])
			const maintainerCalls = mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const deleteCalls = mockEndpoint("DELETE", RULES_URL, () => null)
			const api = await makeWatchedAPI()

			await api.resetDocumentAccessRules.mutateAsync({ docId: DOC_ID })
			await flushPromises()

			expect.soft(deleteCalls).toHaveLength(1)
			expect.soft(rulesCalls).toHaveLength(2)
			expect.soft(treeCalls).toHaveLength(2)
			expect.soft(maintainerCalls).toHaveLength(2)
		})

		it("rejects and reads nothing again when the request fails", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", TREE_URL, () => [])
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const deleteCalls = mockEndpoint("DELETE", RULES_URL, () => {
				throw createError({ status: 409 })
			})
			const api = await makeWatchedAPI()

			await expect(
				api.resetDocumentAccessRules.mutateAsync({ docId: DOC_ID }),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(deleteCalls).toHaveLength(1)
			expect.soft(rulesCalls).toHaveLength(1)
			expect.soft(readQueryData(RULES_KEY)).toEqual(makeRules())
		})
	})

	describe("becomeDocumentMaintainer", { concurrent: false }, () => {
		it.for([
			{
				name: "marks the person's own editor grant without changing its role",
				grants: () => [makeGrant("u1"), { ...makeGrant("u2"), role: "editor" }],
				teams: () => [],
				admin: false,
				expected: () => [
					makeGrant("u1"),
					{ ...makeGrant("u2", true), role: "editor" },
				],
			},
			{
				name: "lists the person on the admin team they belong to",
				grants: () => [teamGrant("g1", "editor"), teamGrant("g2", "admin")],
				teams: () => [makeTeam("g1"), makeTeam("g2")],
				admin: false,
				expected: () => [
					teamGrant("g1", "editor"),
					teamGrant("g2", "admin", ["u3", "u2"]),
				],
			},
			{
				name: "lists the person on their editor team instead of raising their viewer grant",
				grants: () => [
					makeGrant("u1"),
					{ ...makeGrant("u2"), role: "viewer" },
					teamGrant("g1", "editor"),
				],
				teams: () => [makeTeam("g1")],
				admin: false,
				expected: () => [
					makeGrant("u1"),
					{ ...makeGrant("u2"), role: "viewer" },
					teamGrant("g1", "editor", ["u3", "u2"]),
				],
			},
			{
				name: "leaves out a team the person does not belong to",
				grants: () => [teamGrant("g1", "admin")],
				teams: () => [{ ...makeTeam("g1"), userIds: ["u3"] }],
				admin: true,
				expected: () => [teamGrant("g1", "admin"), makeGrant("u2", true)],
			},
			{
				name: "raises an owner's viewer grant to admin",
				grants: () => [{ ...makeGrant("u2"), role: "viewer" }],
				teams: () => [],
				admin: true,
				expected: () => [makeGrant("u2", true)],
			},
			{
				name: "adds an owner without a grant as admin and maintainer",
				grants: () => null,
				teams: () => [],
				admin: true,
				expected: () => [makeGrant("u2", true)],
			},
			{
				name: "raises the person's own editor grant to admin on a document without one",
				grants: () => [{ ...makeGrant("u2"), role: "editor" }],
				teams: () => [],
				admin: true,
				expected: () => [makeGrant("u2", true)],
			},
			{
				name: "gives the person a grant of their own instead of a team's on a document without an admin",
				grants: () => [teamGrant("g1", "editor")],
				teams: () => [makeTeam("g1")],
				admin: true,
				expected: () => [teamGrant("g1", "editor"), makeGrant("u2", true)],
			},
			{
				name: "gives the person a grant of their own when only an empty team is admin",
				grants: () => [teamGrant("g1", "admin")],
				teams: () => [{ ...makeTeam("g1"), userIds: [] }],
				admin: true,
				expected: () => [teamGrant("g1", "admin"), makeGrant("u2", true)],
			},
		])("$name", async ({ grants, teams, admin, expected }, { expect }) => {
			mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				grants: grants(),
			}))
			mockEndpoint("GET", GROUPS_URL, teams)
			mockEndpoint("GET", TREE_URL, () => [])
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = runInApp(() => useDocumentAccessAPI())

			const given = await api.becomeDocumentMaintainer.mutateAsync({
				docId: DOC_ID,
				userId: "u2",
			})

			expect
				.soft(updates.map((call) => call.body))
				.toEqual([{ everyone: "editor", grants: expected() }])
			expect.soft(given).toEqual({ admin: admin, maintainer: true })
		})

		it("saves nothing for a person who already maintains the document", async ({
			expect,
		}) => {
			mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", MAINTAINERS_URL, () => ["u2"])
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = runInApp(() => useDocumentAccessAPI())

			const given = await api.becomeDocumentMaintainer.mutateAsync({
				docId: DOC_ID,
				userId: "u2",
			})

			expect.soft(given).toBeNull()
			expect.soft(groupCalls).toHaveLength(0)
			expect.soft(updates).toHaveLength(0)
		})

		it("rejects and saves nothing for a reader who cannot change the rules", async ({
			expect,
		}) => {
			mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				canManage: false,
			}))
			const groupCalls = mockEndpoint("GET", GROUPS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = runInApp(() => useDocumentAccessAPI())

			await expect(
				api.becomeDocumentMaintainer.mutateAsync({
					docId: DOC_ID,
					userId: "u2",
				}),
			).rejects.toThrow()

			expect.soft(groupCalls).toHaveLength(0)
			expect.soft(updates).toHaveLength(0)
		})

		it("reads the rules, the tree and the maintainers again", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => makeRules())
			const treeCalls = mockEndpoint("GET", TREE_URL, () => [])
			const maintainerCalls = mockEndpoint("GET", MAINTAINERS_URL, () => [])
			mockEndpoint("GET", GROUPS_URL, () => [])
			mockEndpoint("PUT", RULES_URL, () => null)
			const api = await makeWatchedAPI()

			await api.becomeDocumentMaintainer.mutateAsync({
				docId: DOC_ID,
				userId: "u2",
			})
			await flushPromises()

			expect.soft(rulesCalls).toHaveLength(3)
			expect.soft(treeCalls).toHaveLength(2)
			expect.soft(maintainerCalls).toHaveLength(3)
		})

		it("rejects and saves nothing for a document that inherits its rules", async ({
			expect,
		}) => {
			mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				sourceDocumentId: "parent",
				inherited: true,
			}))
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = runInApp(() => useDocumentAccessAPI())

			await expect(
				api.becomeDocumentMaintainer.mutateAsync({
					docId: DOC_ID,
					userId: "u2",
				}),
			).rejects.toThrow()

			expect(updates).toHaveLength(0)
		})

		it("rejects and reads nothing again when the save fails", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			mockEndpoint("GET", GROUPS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => {
				throw createError({ status: 500 })
			})
			const api = runInApp(() => useDocumentAccessAPI())

			await expect(
				api.becomeDocumentMaintainer.mutateAsync({
					docId: DOC_ID,
					userId: "u2",
				}),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(updates).toHaveLength(1)
			expect.soft(rulesCalls).toHaveLength(1)
		})
	})

	describe("becomeDocumentAdmin", { concurrent: false }, () => {
		it.for([
			{
				name: "adds the person as admin and maintainer to rules with neither",
				grants: () => null,
				teams: () => [],
				expected: () => [makeGrant("u2", true)],
				given: { admin: true, maintainer: true },
			},
			{
				name: "adds the person as admin only when the rules keep a maintainer",
				grants: () => [teamGrant("g1", "editor")],
				teams: () => [makeTeam("g1")],
				expected: () => [teamGrant("g1", "editor"), makeGrant("u2")],
				given: { admin: true, maintainer: false },
			},
			{
				name: "raises the person's own grant to admin and keeps its maintainer mark",
				grants: () => [{ ...makeGrant("u2", true), role: "editor" }],
				teams: () => [],
				expected: () => [makeGrant("u2", true)],
				given: { admin: true, maintainer: false },
			},
			{
				name: "adds the person as admin when only an empty team is admin",
				grants: () => [{ ...teamGrant("g1", "admin"), maintainer: true }],
				teams: () => [{ ...makeTeam("g1"), userIds: [] }],
				expected: () => [
					{ ...teamGrant("g1", "admin"), maintainer: true },
					makeGrant("u2", true),
				],
				given: { admin: true, maintainer: true },
			},
		])("$name", async ({ grants, teams, expected, given }, { expect }) => {
			mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				grants: grants(),
			}))
			mockEndpoint("GET", GROUPS_URL, teams)
			mockEndpoint("GET", TREE_URL, () => [])
			mockEndpoint("GET", MAINTAINERS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = runInApp(() => useDocumentAccessAPI())

			const result = await api.becomeDocumentAdmin.mutateAsync({
				docId: DOC_ID,
				userId: "u2",
			})

			expect
				.soft(updates.map((call) => call.body))
				.toEqual([{ everyone: "editor", grants: expected() }])
			expect.soft(result).toEqual(given)
		})

		it("saves nothing for a document that has an admin again", async ({
			expect,
		}) => {
			mockEndpoint("GET", RULES_URL, () => makeRules())
			mockEndpoint("GET", GROUPS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = runInApp(() => useDocumentAccessAPI())

			const given = await api.becomeDocumentAdmin.mutateAsync({
				docId: DOC_ID,
				userId: "u2",
			})

			expect.soft(given).toBeNull()
			expect.soft(updates).toHaveLength(0)
		})

		it.for([
			{
				name: "rejects and saves nothing for a reader who cannot change the rules",
				rules: () => ({ ...makeRules(), grants: [], canManage: false }),
			},
			{
				name: "rejects and saves nothing for a document that inherits its rules",
				rules: () => ({
					...makeRules(),
					grants: [],
					sourceDocumentId: "parent",
					inherited: true,
				}),
			},
		])("$name", async ({ rules }, { expect }) => {
			mockEndpoint("GET", RULES_URL, rules)
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const api = runInApp(() => useDocumentAccessAPI())

			await expect(
				api.becomeDocumentAdmin.mutateAsync({ docId: DOC_ID, userId: "u2" }),
			).rejects.toThrow()

			expect(updates).toHaveLength(0)
		})

		it("reads the rules, the tree and the maintainers again", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				grants: [],
			}))
			const treeCalls = mockEndpoint("GET", TREE_URL, () => [])
			const maintainerCalls = mockEndpoint("GET", MAINTAINERS_URL, () => [])
			mockEndpoint("GET", GROUPS_URL, () => [])
			mockEndpoint("PUT", RULES_URL, () => null)
			const api = await makeWatchedAPI()

			await api.becomeDocumentAdmin.mutateAsync({
				docId: DOC_ID,
				userId: "u2",
			})
			await flushPromises()

			expect.soft(rulesCalls).toHaveLength(3)
			expect.soft(treeCalls).toHaveLength(2)
			expect.soft(maintainerCalls).toHaveLength(2)
		})

		it("rejects and reads nothing again when the save fails", async ({
			expect,
		}) => {
			const rulesCalls = mockEndpoint("GET", RULES_URL, () => ({
				...makeRules(),
				grants: [],
			}))
			mockEndpoint("GET", GROUPS_URL, () => [])
			const updates = mockEndpoint("PUT", RULES_URL, () => {
				throw createError({ status: 500 })
			})
			const api = runInApp(() => useDocumentAccessAPI())

			await expect(
				api.becomeDocumentAdmin.mutateAsync({ docId: DOC_ID, userId: "u2" }),
			).rejects.toThrow()
			await flushPromises()

			expect.soft(updates).toHaveLength(1)
			expect.soft(rulesCalls).toHaveLength(1)
		})
	})
})

function makeRules(): DocumentAccessRules {
	return {
		sourceDocumentId: DOC_ID,
		inherited: false,
		everyone: "editor",
		grants: [makeGrant("u1", true)],
		canManage: true,
	}
}

function makeGrant(userId: string, maintainer = false): DocumentGrant {
	return {
		subject: { type: "user", id: userId },
		role: "admin",
		maintainer: maintainer,
	}
}

// a read-again only fetches a query someone watches, so the rules, the document
// tree and the maintainers are watched and loaded first
async function makeWatchedAPI() {
	return await runInApp(async () => {
		const api = useDocumentAccessAPI()
		const documentAPI = useDocumentAPI()

		await Promise.all([
			api.useFetchDocumentAccessRules(DOC_ID, true).refresh(),
			documentAPI.fetchDocumentTree.refresh(),
			documentAPI.useFetchDocumentMaintainersByDocId(DOC_ID).refresh(),
		])

		return api
	})
}

// caches the rules of two documents, as earlier panels would have
async function makeCachedAPI() {
	return await runInApp(async () => {
		const api = useDocumentAccessAPI()

		await Promise.all([
			api.useFetchDocumentAccessRules(DOC_ID, true).refresh(),
			api.useFetchDocumentAccessRules(OTHER_DOC_ID, true).refresh(),
		])

		return api
	})
}

function teamGrant(
	id: string,
	role: DocumentGrantRole,
	maintainerIds = ["u3"],
): DocumentGrant {
	return {
		subject: { type: "group", id: id },
		role: role,
		maintainer: false,
		options: { maintainerIds: maintainerIds },
	}
}

function makeTeam(id: string): AccessGroup {
	return {
		id: id,
		organizationId: "org-1",
		name: id,
		image: null,
		userIds: ["u2", "u3"],
		createdAt: "2026-01-01T00:00:00Z",
		updatedAt: "2026-01-01T00:00:00Z",
	}
}
