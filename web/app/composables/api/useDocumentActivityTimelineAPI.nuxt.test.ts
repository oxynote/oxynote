import { flushPromises } from "@vue/test-utils"
import { createError } from "h3"
import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	makeXid,
	mockEndpoint,
	runInApp,
} from "./test-helpers"
import useDocumentActivityTimelineAPI from "./useDocumentActivityTimelineAPI"

const DOC_ID = makeXid("doc")
const OTHER_DOC_ID = makeXid("other")
const ACTIVITY_TIMELINE_URL = `/api/documents/${DOC_ID}/activity`

// creating a factory query eagerly loads it once; refresh() joins that
// in-flight load (or reuses its fresh result) instead of forcing a second
// request, which keeps the call accounting deterministic
describe("useDocumentActivityTimelineAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(clearQueryCache)

	afterEach(disposeMockEndpoints)

	describe("useFetchDocumentActivityTimelineByDocId", () => {
		it("fetches the first page without params when no filter is set", async ({
			expect,
		}) => {
			const page = makePage("e1", null)
			const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, () => page)
			const activityTimeline = fetchActivityTimeline(DOC_ID, {
				categories: [],
				branchIds: [],
				userIds: [],
				actorKinds: [],
				commentStatuses: [],
			})
			await activityTimeline.refresh()

			expect(activityTimeline.data.value?.pages).toEqual([
				{ entries: page.entries, hasPrevious: false, hasNext: false },
			])
			expect(activityTimeline.hasNextPage.value).toBe(false)
			expect(calls).toHaveLength(1)
			expect(calls[0]?.query).toEqual({})
		})

		it("sends every filter and repeats the ones with several values", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, () =>
				makePage("e1", null),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, {
				categories: ["content", "comment"],
				branchIds: ["b1", "b2"],
				userIds: ["u1", "u2"],
				actorKinds: ["user", "mcp"],
				from: "2026-11-01T00:00:00.000Z",
				to: "2026-11-03T00:00:00.000Z",
				commentStatuses: ["open", "detached"],
				commentId: "c1",
				sort: "oldest",
				limit: 20,
			})
			await activityTimeline.refresh()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.query).toEqual({
				category: ["content", "comment"],
				branchId: ["b1", "b2"],
				userId: ["u1", "u2"],
				actorKind: ["user", "mcp"],
				from: "2026-11-01T00:00:00.000Z",
				to: "2026-11-03T00:00:00.000Z",
				commentStatus: ["open", "detached"],
				commentId: "c1",
				sort: "oldest",
				limit: "20",
			})
		})

		it.for([
			{
				sort: "newest" as const,
				log: entryRange(6, 1),
				expected: [
					["e06", "e05", "e04"],
					["e03", "e02"],
				],
				range: { sort: "newest", to: "2026-11-02T09:04:00.001Z" },
			},
			{
				sort: "oldest" as const,
				log: entryRange(6, 1),
				expected: [
					["e01", "e02", "e03"],
					["e04", "e05"],
				],
				range: { sort: "oldest", from: entryTime("e03") },
			},
		])(
			"loads the next page with the same filters, $sort first",
			async ({ sort, log, expected, range }, { expect }) => {
				const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
					makeLogPage(log, call.query),
				)
				const activityTimeline = fetchActivityTimeline(DOC_ID, {
					categories: ["tag"],
					sort: sort,
					limit: 3,
				})
				await activityTimeline.refresh()
				await activityTimeline.loadNextPage()

				expect(entryIds(activityTimeline.data.value?.pages)).toEqual(expected)
				expect(activityTimeline.hasNextPage.value).toBe(true)
				expect(calls.map((call) => call.query)).toEqual([
					{ category: "tag", sort: sort, limit: "3" },
					{ category: "tag", limit: "3", ...range },
				])
			},
		)

		it("requests nothing more after the last page", async ({ expect }) => {
			const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, () =>
				makePage("e1", null),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, {})
			await activityTimeline.refresh()
			await activityTimeline.loadNextPage()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([["e1"]])
			expect(calls).toHaveLength(1)
		})

		it("starts at the first page again when a filter changes", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				call.query.category
					? makePage("tag", null)
					: makeLogPage(entryRange(5, 1), call.query),
			)
			const params = ref<DocumentActivityTimelineParams>({ limit: 3 })
			const activityTimeline = fetchActivityTimeline(DOC_ID, params)
			await activityTimeline.refresh()
			await activityTimeline.loadNextPage()

			params.value = { categories: ["tag"] }
			await nextTick()
			await activityTimeline.refresh()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([["tag"]])
			expect(activityTimeline.hasNextPage.value).toBe(false)
			expect(calls).toHaveLength(3)
			expect(calls.at(-1)?.query).toEqual({ category: "tag" })
		})

		it("keeps the old filters for a refetch that runs while they change", async ({
			expect,
		}) => {
			const params = ref<DocumentActivityTimelineParams>({
				actorKinds: ["user"],
				limit: 3,
			})
			let shouldChangeFilter = false
			const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) => {
				if (shouldChangeFilter) {
					shouldChangeFilter = false
					params.value = { actorKinds: ["mcp"], limit: 3 }
				}

				return makeLogPage(entryRange(5, 1), call.query)
			})
			const activityTimeline = fetchActivityTimeline(DOC_ID, params)
			await activityTimeline.refresh()
			await activityTimeline.loadNextPage()
			calls.splice(0)
			shouldChangeFilter = true
			await activityTimeline.refetch()
			await flushPromises()

			expect(
				calls.filter((call) => call.query.actorKind === "user"),
			).toHaveLength(2)
			expect(
				calls
					.filter((call) => call.query.actorKind === "mcp")
					.map((call) => call.query),
			).toEqual([{ actorKind: "mcp", limit: "3" }])
		})

		it.for([
			{ sort: "newest" as const, top: entryRange(30, 18) },
			{ sort: "oldest" as const, top: entryRange(13, 1).reverse() },
		])(
			"drops pages from the top on the way down and loads them again on the way up, $sort first",
			async ({ sort, top }, { expect }) => {
				mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
					makeLogPage(entryRange(30, 1), call.query),
				)
				const list = entryRange(30, 1)

				if (sort === "oldest") {
					list.reverse()
				}

				const activityTimeline = fetchActivityTimeline(DOC_ID, {
					sort: sort,
					limit: 4,
				})
				const loadedIds = () =>
					entryIds(activityTimeline.data.value?.pages)?.flat() ?? []
				await activityTimeline.refresh()

				while (activityTimeline.hasNextPage.value) {
					await activityTimeline.loadNextPage()
				}

				expect(activityTimeline.data.value?.pages).toHaveLength(5)
				expect(activityTimeline.hasPreviousPage.value).toBe(true)
				expect(loadedIds()).toEqual(list.slice(-loadedIds().length))

				while (activityTimeline.hasPreviousPage.value) {
					await activityTimeline.loadPreviousPage()
				}

				expect(activityTimeline.data.value?.pages).toHaveLength(5)
				expect(activityTimeline.hasNextPage.value).toBe(true)
				expect(loadedIds()).toEqual(top)
			},
		)

		it("keeps the loaded entries on a refetch and offers new ones as a previous page", async ({
			expect,
		}) => {
			let log = entryRange(6, 1)
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				makeLogPage(log, call.query),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, { limit: 3 })
			await activityTimeline.refresh()
			await activityTimeline.loadNextPage()

			log = entryRange(8, 1)
			await activityTimeline.refetch()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e06", "e05", "e04"],
				["e03", "e02"],
			])
			expect(activityTimeline.hasPreviousPage.value).toBe(true)

			await activityTimeline.loadPreviousPage()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e08", "e07"],
				["e06", "e05", "e04"],
				["e03", "e02"],
			])
			expect(activityTimeline.hasPreviousPage.value).toBe(false)
		})

		it("loads several pages of new entries one by one, without gaps", async ({
			expect,
		}) => {
			let log = entryRange(4, 1)
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				makeLogPage(log, call.query),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, { limit: 4 })
			await activityTimeline.refresh()
			log = entryRange(12, 1)
			await activityTimeline.refetch()

			while (activityTimeline.hasPreviousPage.value) {
				await activityTimeline.loadPreviousPage()
			}

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e12", "e11"],
				["e10", "e09", "e08"],
				["e07", "e06", "e05"],
				["e04", "e03", "e02", "e01"],
			])
		})

		it("adds new entries to the top page on a refetch while it has room", async ({
			expect,
		}) => {
			let log = entryRange(2, 1)
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				makeLogPage(log, call.query),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, { limit: 5 })
			await activityTimeline.refresh()

			log = entryRange(3, 1)
			await activityTimeline.refetch()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e03", "e02", "e01"],
			])
			expect(activityTimeline.hasPreviousPage.value).toBe(false)
			expect(activityTimeline.hasNextPage.value).toBe(false)
		})

		it("adds new entries at the end on a refetch when the oldest come first", async ({
			expect,
		}) => {
			let log = entryRange(2, 1)
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				makeLogPage(log, call.query),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, {
				sort: "oldest",
				limit: 5,
			})
			await activityTimeline.refresh()

			log = entryRange(3, 1)
			await activityTimeline.refetch()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e01", "e02", "e03"],
			])
		})

		it("keeps the other entries when the first page's last one is deleted", async ({
			expect,
		}) => {
			let log = entryRange(6, 1)
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				makeLogPage(log, call.query),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, { limit: 3 })
			await activityTimeline.refresh()
			await activityTimeline.loadNextPage()

			log = log.filter((id) => id !== "e04")
			await activityTimeline.refetch()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e06", "e05"],
				["e03", "e02"],
			])
		})

		it("keeps the pages below a top page whose entries are all deleted", async ({
			expect,
		}) => {
			let log = entryRange(3, 1)
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				makeLogPage(log, call.query),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, { limit: 3 })
			await activityTimeline.refresh()
			log = entryRange(4, 1)
			await activityTimeline.refetch()
			await activityTimeline.loadPreviousPage()
			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e04"],
				["e03", "e02", "e01"],
			])

			log = entryRange(3, 1)
			await activityTimeline.refetch()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				[],
				["e03", "e02", "e01"],
			])
		})

		it("loads entries made at the same time once each", async ({ expect }) => {
			// the ids with a letter share the minute of the plain id
			const log = ["e04", "e03c", "e03b", "e03a", "e02", "e01"]
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) =>
				makeLogPage(log, call.query),
			)
			const activityTimeline = fetchActivityTimeline(DOC_ID, { limit: 4 })
			await activityTimeline.refresh()
			await activityTimeline.loadNextPage()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([
				["e04", "e03c", "e03b", "e03a"],
				["e02"],
			])
		})

		it("fetches the other document's log when the document changes", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, () =>
				makePage("e1", null),
			)
			const otherCalls = mockEndpoint(
				"GET",
				`/api/documents/${OTHER_DOC_ID}/activity`,
				() => makePage("other", null),
			)
			const docId = ref(DOC_ID)
			const activityTimeline = fetchActivityTimeline(docId, {})
			await activityTimeline.refresh()

			docId.value = OTHER_DOC_ID
			await nextTick()
			await activityTimeline.refresh()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([["other"]])
			expect(calls).toHaveLength(1)
			expect(otherCalls).toHaveLength(1)
		})

		it("waits until it is enabled", async ({ expect }) => {
			const calls = mockEndpoint("GET", ACTIVITY_TIMELINE_URL, () =>
				makePage("e1", null),
			)
			const enabled = ref(false)
			const activityTimeline = fetchActivityTimeline(DOC_ID, {}, enabled)
			await flushPromises()
			expect(calls).toHaveLength(0)

			enabled.value = true
			await nextTick()
			await activityTimeline.refresh()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([["e1"]])
			expect(calls).toHaveLength(1)
		})

		it("requests nothing without a document id", async ({ expect }) => {
			const calls = mockEndpoint("GET", "/api/documents//activity", () =>
				makePage("e1", null),
			)
			const activityTimeline = fetchActivityTimeline(null, {})
			await activityTimeline.refetch()

			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([[]])
			expect(calls).toHaveLength(0)
		})

		it("keeps the loaded pages when the next one fails", async ({ expect }) => {
			mockEndpoint("GET", ACTIVITY_TIMELINE_URL, (call) => {
				if (call.query.to) {
					throw createError({ status: 400 })
				}

				return makePage("e1", "1:e1")
			})
			const activityTimeline = fetchActivityTimeline(DOC_ID, {})
			await activityTimeline.refresh()
			await activityTimeline.loadNextPage()

			expect(activityTimeline.status.value).toBe("error")
			expect(entryIds(activityTimeline.data.value?.pages)).toEqual([["e1"]])
			expect(activityTimeline.hasNextPage.value).toBe(true)
		})
	})
})

function fetchActivityTimeline(
	docId: MaybeRefOrGetter<string | null>,
	params: MaybeRefOrGetter<DocumentActivityTimelineParams>,
	enabled: MaybeRefOrGetter<boolean> = true,
) {
	return runInApp(() =>
		useDocumentActivityTimelineAPI().useFetchDocumentActivityTimelineByDocId(
			docId,
			params,
			enabled,
		),
	)
}

function makePage(
	entryId: string,
	next: string | null,
): DocumentActivityTimelineResponse {
	return {
		entries: [
			{
				id: entryId,
				type: "document.renamed",
				actor: { kind: "user", userId: "u1" },
				branch: { id: "b1", name: "main" },
				data: { from: "Container API", to: "Tracking API" },
				createdAt: "2026-11-02T09:12:00Z",
				updatedAt: "2026-11-02T09:12:20Z",
			},
		],
		next: next,
	}
}

// answers like the server does for a log given from newest to oldest. The
// digits in an entry's id are also its minute.
function makeLogPage(
	log: string[],
	query: Record<string, unknown>,
): DocumentActivityTimelineResponse {
	const { from, to, sort, limit } = query
	const matching = log.filter(
		(id) =>
			(typeof from !== "string" ||
				Date.parse(entryTime(id)) >= Date.parse(from)) &&
			(typeof to !== "string" || Date.parse(entryTime(id)) < Date.parse(to)),
	)

	if (sort === "oldest") {
		matching.reverse()
	}

	const ids = matching.slice(0, Number(limit))

	return {
		entries: ids.flatMap((id) =>
			makePage(id, null).entries.map((entry) => ({
				...entry,
				createdAt: entryTime(id),
			})),
		),
		next: matching.length > ids.length ? "cursor" : null,
	}
}

function entryTime(id: string): string {
	return `2026-11-02T09:${id.slice(1, 3)}:00Z`
}

function entryRange(newest: number, oldest: number): string[] {
	return Array.from(
		{ length: newest - oldest + 1 },
		(_, index) => `e${String(newest - index).padStart(2, "0")}`,
	)
}

function entryIds(
	pages: { entries: DocumentActivityTimelineEntry[] }[] | undefined,
) {
	return pages?.map((page) => page.entries.map((entry) => entry.id))
}
