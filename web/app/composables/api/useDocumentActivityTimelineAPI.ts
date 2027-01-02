import type { UseInfiniteQueryData } from "@pinia/colada"

export const DOCUMENT_ACTIVITY_TIMELINE_QUERY_KEYS = {
	list: (docId: string, params: DocumentActivityTimelineParams) =>
		["documents", docId, "activity-timeline", params] as const,
	listRoot: (docId: string) =>
		["documents", docId, "activity-timeline"] as const,
}

// how many pages the list keeps. Loading a page past that drops the one at
// the other end, which loads again once the reader scrolls back. A page has
// about 50 entries, so the kept ones are always taller than the screen.
const MAX_LOADED_PAGES = 5

interface ActivityTimelinePage {
	// in the order of the list
	entries: DocumentActivityTimelineEntry[]
	// whether the list goes on above and below the page
	hasPrevious: boolean
	hasNext: boolean
}

// a page that starts next to an entry, or at it when inclusive is set
interface ActivityTimelinePageParam {
	direction: "previous" | "next"
	entry: Pick<DocumentActivityTimelineEntry, "id" | "createdAt">
	inclusive?: boolean
}

export default function () {
	const { $coreAPIClient } = useNuxtApp()

	async function fetchEntries(
		docId: string,
		params: DocumentActivityTimelineParams,
	) {
		const searchParams = makeActivityTimelineSearchParams(params)

		return await $coreAPIClient<DocumentActivityTimelineResponse>(
			`/api/documents/${docId}/activity?${searchParams.toString()}`,
			{ method: "GET" },
		)
	}

	// readPage reads the entries next to an entry that is already loaded. The
	// cursor of the API only leads down the list, but dropped pages also have
	// to load again from below. So the page is found by the entry's time.
	async function readPage(
		docId: string,
		params: DocumentActivityTimelineParams,
		{ direction, entry, inclusive }: ActivityTimelinePageParam,
	): Promise<ActivityTimelinePage> {
		// newer entries are above when the newest come first, and below when
		// the oldest do
		const newerDirection = params.sort === "oldest" ? "next" : "previous"
		const res = await fetchEntries(docId, {
			...params,
			...(direction === newerDirection
				? { sort: "oldest", from: entry.createdAt }
				: { sort: "newest", to: justAfter(entry.createdAt) }),
		})
		// the time range also returns the entry itself, and the ones made at
		// the same time on its other side. They are not part of this page. The
		// entry can be gone, because an undone rename is deleted.
		const index = res.entries.findIndex((e) => e.id === entry.id)
		const start = inclusive ? Math.max(index, 0) : index + 1
		const entries = res.entries.slice(start)
		const hasMore = res.next !== null

		return direction === "previous"
			? { entries: entries.reverse(), hasPrevious: hasMore, hasNext: true }
			: { entries: entries, hasPrevious: true, hasNext: hasMore }
	}

	function useFetchDocumentActivityTimelineByDocId(
		docIdRef: MaybeRefOrGetter<string | null | undefined>,
		paramsRef: MaybeRefOrGetter<DocumentActivityTimelineParams>,
		enabledRef: MaybeRefOrGetter<boolean>,
	) {
		return useInfiniteQuery(() => {
			// a refetch loads the pages one by one. Read the filters here and
			// not in the query, so all its pages use the same ones.
			const docId = toValue(docIdRef)
			const params = toValue(paramsRef)

			return {
				key: DOCUMENT_ACTIVITY_TIMELINE_QUERY_KEYS.list(docId || "", params),
				query: async ({
					pageParam,
					entry: cacheEntry,
				}): Promise<ActivityTimelinePage> => {
					if (!docId) {
						return { entries: [], hasPrevious: false, hasNext: false }
					}

					if (pageParam) {
						return await readPage(docId, params, pageParam)
					}

					const loaded = cacheEntry.state.value.data as
						| UseInfiniteQueryData<
								ActivityTimelinePage,
								ActivityTimelinePageParam | null
						  >
						| undefined
					const loadedPage = loaded?.pages[0]
					const lastEntry = loadedPage?.entries.at(-1)

					// a refetch of the first page reads up from its last entry. New
					// entries that do not fit become a previous page. Otherwise they
					// would push loaded entries out at the bottom.
					if (loadedPage && lastEntry && params.sort !== "oldest") {
						const page = await readPage(docId, params, {
							direction: "previous",
							entry: lastEntry,
							inclusive: true,
						})

						return { ...page, hasNext: loadedPage.hasNext }
					}

					const res = await fetchEntries(docId, params)

					return {
						entries: res.entries,
						hasPrevious: false,
						hasNext: res.next !== null,
					}
				},
				initialPageParam: null as ActivityTimelinePageParam | null,
				getNextPageParam: nextPageParam,
				getPreviousPageParam: previousPageParam,
				maxPages: MAX_LOADED_PAGES,
				enabled: !!docId && toValue(enabledRef),
				refetchOnMount: false,
				refetchOnWindowFocus: false,
				refetchOnReconnect: false,
				staleTime: 3 * 60 * 1000, // 3 mins
				autoRefetch: true,
			}
		})
	}

	return {
		useFetchDocumentActivityTimelineByDocId,
	}
}

function nextPageParam(
	page: ActivityTimelinePage,
	_pages: ActivityTimelinePage[],
	pageParam: ActivityTimelinePageParam | null,
): ActivityTimelinePageParam | null {
	const lastEntry = page.entries.at(-1)

	if (!page.hasNext) {
		return null
	}

	if (lastEntry) {
		return { direction: "next", entry: pickPlace(lastEntry) }
	}

	// a refetched page is empty when its entries are gone. The entry it was
	// read from sits below it, so the list goes on there.
	return pageParam?.direction === "previous"
		? { direction: "next", entry: pageParam.entry, inclusive: true }
		: null
}

function previousPageParam(
	page: ActivityTimelinePage,
): ActivityTimelinePageParam | null {
	const firstEntry = page.entries[0]

	return page.hasPrevious && firstEntry
		? { direction: "previous", entry: pickPlace(firstEntry) }
		: null
}

function pickPlace({ id, createdAt }: DocumentActivityTimelineEntry) {
	return { id, createdAt }
}

// the API leaves out the entries made at "to" itself. Dates here hold
// milliseconds, and the API's times are finer, so this is the next one.
function justAfter(time: string): string {
	return new Date(Date.parse(time) + 1).toISOString()
}

function makeActivityTimelineSearchParams(
	params: DocumentActivityTimelineParams,
): URLSearchParams {
	const searchParams = new URLSearchParams()

	params.categories?.forEach((category) => {
		searchParams.append("category", category)
	})
	params.branchIds?.forEach((branchId) => {
		searchParams.append("branchId", branchId)
	})
	params.userIds?.forEach((userId) => {
		searchParams.append("userId", userId)
	})
	params.actorKinds?.forEach((actorKind) => {
		searchParams.append("actorKind", actorKind)
	})
	params.commentStatuses?.forEach((commentStatus) => {
		searchParams.append("commentStatus", commentStatus)
	})

	if (params.from) {
		searchParams.set("from", params.from)
	}

	if (params.to) {
		searchParams.set("to", params.to)
	}

	if (params.commentId) {
		searchParams.set("commentId", params.commentId)
	}

	if (params.sort) {
		searchParams.set("sort", params.sort)
	}

	if (params.limit) {
		searchParams.set("limit", String(params.limit))
	}

	return searchParams
}
