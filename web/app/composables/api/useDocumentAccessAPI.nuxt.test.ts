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
const RULES_KEY = ["documents", DOC_ID, "access", "rules"]
const TREE_URL = "/api/documents/tree"
const MAINTAINERS_URL = `/api/documents/${DOC_ID}/maintainers`

describe("useDocumentAccessAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(clearQueryCache)

	afterEach(disposeMockEndpoints)

	describe("useFetchDocumentAccessRules", () => {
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

	describe("updateDocumentAccessRules", () => {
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

	describe("resetDocumentAccessRules", () => {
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
