import { nanoid } from "nanoid"
import type {
	DocumentTreeElement,
	DocumentTreeResponse,
	TagCreateRequest,
	TagCreateResponse,
	TagTreeElement,
	TagTreeResponse,
	TagTreeUpdateRequest,
	TagUpdateRequest,
	TagVisibilityRequest,
	UnprocessedTagTreeUpdateRequest,
	BranchTagRequest,
	BranchTagsResponse,
} from "~/utils"
import isDeepEqual from "fast-deep-equal"
import { DOCUMENT_QUERY_KEYS } from "./useDocumentAPI"

export const TAG_QUERY_KEYS = {
	// the prefix every tag query shares, for invalidating all of them at once
	all: ["tags"] as const,
	tree: ["tags", "tree"] as const,
	branches: ["tags", "branch"] as const,
	branch: (branchId: string) => ["tags", "branch", branchId] as const,
}

export default function () {
	const { $coreAPIClient } = useNuxtApp()
	const queryCache = useQueryCache()

	const fetchTagTree = useQuery({
		key: TAG_QUERY_KEYS.tree,
		query: async () => {
			return await $coreAPIClient<TagTreeResponse>(`/api/tags/tree`, {
				method: "GET",
			})
		},
		refetchOnMount: false,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 3 * 60 * 1000, // 3mins
		autoRefetch: true,
	})

	const updateTagTree = useMutation<
		any,
		UnprocessedTagTreeUpdateRequest,
		Error,
		{
			newTree: TagTreeResponse
			oldTree: TagTreeResponse | undefined
			finalReq: TagTreeUpdateRequest
		}
	>({
		onMutate(req) {
			if (!isXid(req.id)) {
				// optimisticInserts use nanoid
				return
			}

			const oldTree = clone(
				queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
			)
			const newTree = clone(oldTree) ?? []

			const oldIndex = newTree.findIndex((tag) => tag.id === req.id)
			if (oldIndex === -1) {
				throw new Error("invalid tag tree update data")
			}

			const [movedTag] = newTree.splice(oldIndex, 1)
			if (!movedTag) {
				throw new Error("invalid tag tree update data")
			}

			// a null insertBeforeId means the very top; an unknown one would
			// otherwise resolve to -1 and splice the tag in from the end
			let newIndex = 0

			if (req.insertBeforeId) {
				const insertBefore = newTree.findIndex(
					(tag) => tag.id === req.insertBeforeId,
				)
				if (insertBefore === -1) {
					throw new Error("invalid tag tree update data")
				}

				newIndex = insertBefore
			}

			newTree.splice(newIndex, 0, movedTag)

			const finalReq: TagTreeUpdateRequest = {
				id: req.id,
				sortIndex: newIndex,
			}

			queryCache.setQueryData(TAG_QUERY_KEYS.tree, newTree)
			queryCache.cancelQueries({ key: TAG_QUERY_KEYS.tree })

			return { newTree, oldTree, finalReq }
		},
		mutation: async (req, ctx) => {
			if (!isXid(req.id)) {
				// optimisticInserts use nanoid — onMutate bails out without a
				// context for them, so the guard runs before touching it
				return
			}

			await $coreAPIClient(`/api/tags/tree`, {
				method: "PUT",
				body: ctx.finalReq,
			})
		},
		async onSuccess(_data, req) {
			if (!isXid(req.id)) {
				return
			}

			await queryCache.invalidateQueries({ key: TAG_QUERY_KEYS.tree })
		},
		onError(_err, _req, { oldTree, newTree }) {
			const cachedTree = queryCache.getQueryData(TAG_QUERY_KEYS.tree)
			if (!isDeepEqual(newTree, cachedTree)) {
				return
			}

			// rollback
			queryCache.setQueryData(TAG_QUERY_KEYS.tree, oldTree)
		},
	})

	const createTag = useMutation({
		onMutate(req: TagCreateRequest) {
			const oldTree = clone(
				queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
			)
			const newTreeElem: TagTreeElement = {
				id: nanoid(),
				tagName: req.tagName,
				color: req.color,
				hidden: false,
				documents: null,
				localOptimisticInsert: true,
			}

			// a new tag lands at the end, which is where core appends it
			const newTree = [...(clone(oldTree) ?? []), newTreeElem]

			queryCache.setQueryData(TAG_QUERY_KEYS.tree, newTree)
			queryCache.cancelQueries({ key: TAG_QUERY_KEYS.tree })

			return { newTree, oldTree, newTreeElem }
		},
		mutation: async (req: TagCreateRequest) => {
			return await $coreAPIClient<TagCreateResponse>(`/api/tags`, {
				method: "POST",
				body: req,
			})
		},
		async onSuccess() {
			await queryCache.invalidateQueries({ key: TAG_QUERY_KEYS.tree })
		},
		onError(_err, _req, { oldTree, newTree }) {
			const cachedTree = queryCache.getQueryData(TAG_QUERY_KEYS.tree)
			if (!isDeepEqual(newTree, cachedTree)) {
				return
			}

			// rollback
			queryCache.setQueryData(TAG_QUERY_KEYS.tree, oldTree)
		},
	})

	const updateTag = useMutation({
		onMutate({ id, req }: { id: string; req: TagUpdateRequest }) {
			if (!isXid(id)) {
				// optimisticInserts use nanoid
				return
			}

			const oldTree = clone(
				queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
			)
			const newTree = clone(oldTree) ?? []

			const tag = newTree.find((t) => t.id === id)
			if (!tag) {
				throw new Error("invalid tag data")
			}

			tag.tagName = req.tagName ?? tag.tagName
			tag.color = req.color ?? tag.color

			queryCache.setQueryData(TAG_QUERY_KEYS.tree, newTree)
			queryCache.cancelQueries({ key: TAG_QUERY_KEYS.tree })

			return { newTree, oldTree }
		},
		mutation: async ({ id, req }: { id: string; req: TagUpdateRequest }) => {
			if (!isXid(id)) {
				// optimisticInserts use nanoid
				return
			}

			await $coreAPIClient(`/api/tags/${id}`, {
				method: "PUT",
				body: req,
			})
		},
		async onSuccess(_data, { id }) {
			if (!isXid(id)) {
				return
			}

			await queryCache.invalidateQueries({ key: TAG_QUERY_KEYS.tree })
		},
		onError(_err, _req, { oldTree, newTree }) {
			const cachedTree = queryCache.getQueryData(TAG_QUERY_KEYS.tree)
			if (!isDeepEqual(newTree, cachedTree)) {
				return
			}

			// rollback
			queryCache.setQueryData(TAG_QUERY_KEYS.tree, oldTree)
		},
	})

	const updateTagVisibility = useMutation({
		onMutate({ id, req }: { id: string; req: TagVisibilityRequest }) {
			if (!isXid(id)) {
				// optimisticInserts use nanoid
				return
			}

			const oldTree = clone(
				queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
			)
			const newTree = clone(oldTree) ?? []

			const tag = newTree.find((t) => t.id === id)
			if (!tag) {
				throw new Error("invalid tag visibility data")
			}

			tag.hidden = req.hidden

			queryCache.setQueryData(TAG_QUERY_KEYS.tree, newTree)
			queryCache.cancelQueries({ key: TAG_QUERY_KEYS.tree })

			return { newTree, oldTree }
		},
		mutation: async ({
			id,
			req,
		}: {
			id: string
			req: TagVisibilityRequest
		}) => {
			if (!isXid(id)) {
				// optimisticInserts use nanoid
				return
			}

			await $coreAPIClient(`/api/tags/${id}/visibility`, {
				method: "PUT",
				body: req,
			})
		},
		async onSuccess(_data, { id }) {
			if (!isXid(id)) {
				return
			}

			await queryCache.invalidateQueries({ key: TAG_QUERY_KEYS.tree })
		},
		onError(_err, _req, { oldTree, newTree }) {
			const cachedTree = queryCache.getQueryData(TAG_QUERY_KEYS.tree)
			if (!isDeepEqual(newTree, cachedTree)) {
				return
			}

			// rollback
			queryCache.setQueryData(TAG_QUERY_KEYS.tree, oldTree)
		},
	})

	const deleteTag = useMutation({
		onMutate(id: string) {
			if (!isXid(id)) {
				// optimisticInserts use nanoid
				return
			}

			const oldTree = clone(
				queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
			)
			const newTree = (clone(oldTree) ?? []).filter((tag) => tag.id !== id)

			queryCache.setQueryData(TAG_QUERY_KEYS.tree, newTree)
			queryCache.cancelQueries({ key: TAG_QUERY_KEYS.tree })

			return { newTree, oldTree }
		},
		mutation: async (id: string) => {
			if (!isXid(id)) {
				// optimisticInserts use nanoid
				return
			}

			await $coreAPIClient(`/api/tags/${id}`, {
				method: "DELETE",
			})
		},
		async onSuccess(_data, id) {
			if (!isXid(id)) {
				return
			}

			await queryCache.invalidateQueries({ key: TAG_QUERY_KEYS.tree })
		},
		onError(_err, _id, { oldTree, newTree }) {
			const cachedTree = queryCache.getQueryData(TAG_QUERY_KEYS.tree)
			if (!isDeepEqual(newTree, cachedTree)) {
				return
			}

			// rollback
			queryCache.setQueryData(TAG_QUERY_KEYS.tree, oldTree)
		},
	})

	function useFetchBranchTags(
		docIdRef: MaybeRefOrGetter<string | null | undefined>,
		branchIdRef: MaybeRefOrGetter<string | null | undefined>,
	) {
		return useQuery({
			key: () => TAG_QUERY_KEYS.branch(toValue(branchIdRef) || ""),
			query: async () => {
				const docId = toValue(docIdRef)
				const branchId = toValue(branchIdRef)
				if (!docId || !branchId) {
					return []
				}

				return await $coreAPIClient<BranchTagsResponse>(
					`/api/documents/${docId}/branches/${branchId}/tags`,
					{
						method: "GET",
					},
				)
			},
			enabled: () => !!toValue(docIdRef) && !!toValue(branchIdRef),
			// the header remounts on every branch switch, and a merge
			// invalidates the target's list while it is unmounted. Refetching
			// on mount only fetches a stale entry, so a fresh one stays put
			refetchOnMount: true,
			refetchOnWindowFocus: false,
			refetchOnReconnect: false,
			staleTime: 6 * 60 * 1000, // 6 mins
			autoRefetch: true,
		})
	}

	const assignBranchTag = useMutation({
		onMutate(req: BranchTagRequest) {
			if (!isXid(req.documentId) || !isXid(req.branchId) || !isXid(req.tagId)) {
				// optimisticInserts use nanoid
				return
			}

			const oldTree = clone(
				queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
			)
			const newTree = clone(oldTree) ?? []

			const tag = newTree.find((t) => t.id === req.tagId)
			if (!tag) {
				throw new Error("invalid document tag data")
			}

			// the tag tree carries whole document subtrees, so the row is
			// copied out of the document tree rather than invented here. A
			// caller the document tree has not reached yet — the editor, on a
			// document opened before the sidebar loaded — still assigns; it
			// just waits for the refetch to draw the row. The tree lists a
			// document under a tag by its default branch alone, so tagging any
			// other branch draws nothing.
			const doc = findDocument(
				queryCache.getQueryData<DocumentTreeResponse>(
					DOCUMENT_QUERY_KEYS.root,
				) ?? [],
				req.documentId,
			)

			if (doc?.defaultBranchId === req.branchId) {
				tag.documents = [...(tag.documents ?? []), clone(doc)]

				queryCache.setQueryData(TAG_QUERY_KEYS.tree, newTree)
				queryCache.cancelQueries({ key: TAG_QUERY_KEYS.tree })
			}

			// the branch's own list is only touched once it has been read:
			// seeding it here would hand a later mount a list holding this
			// tag alone
			const branchKey = TAG_QUERY_KEYS.branch(req.branchId)
			const oldBranchTags = clone(
				queryCache.getQueryData<BranchTagsResponse>(branchKey),
			)
			const newBranchTags = oldBranchTags
				? [...oldBranchTags.filter((id) => id !== req.tagId), req.tagId]
				: undefined

			if (newBranchTags) {
				queryCache.setQueryData(branchKey, newBranchTags)
				queryCache.cancelQueries({ key: branchKey })
			}

			return { newTree, oldTree, newBranchTags, oldBranchTags }
		},
		mutation: async (req: BranchTagRequest) => {
			if (!isXid(req.documentId) || !isXid(req.branchId) || !isXid(req.tagId)) {
				// optimisticInserts use nanoid
				return
			}

			await $coreAPIClient(
				`/api/documents/${req.documentId}/branches/${req.branchId}/tags`,
				{
					method: "POST",
					body: { tagId: req.tagId },
				},
			)
		},
		async onSuccess(_data, req) {
			if (!isXid(req.documentId) || !isXid(req.branchId) || !isXid(req.tagId)) {
				return
			}

			await queryCache.invalidateQueries({ key: TAG_QUERY_KEYS.tree })
			await queryCache.invalidateQueries({
				key: TAG_QUERY_KEYS.branch(req.branchId),
			})
		},
		onError(_err, req, { oldTree, newTree, oldBranchTags, newBranchTags }) {
			rollbackBranchTags(req.branchId, oldBranchTags, newBranchTags)

			const cachedTree = queryCache.getQueryData(TAG_QUERY_KEYS.tree)
			if (!isDeepEqual(newTree, cachedTree)) {
				return
			}

			// rollback
			queryCache.setQueryData(TAG_QUERY_KEYS.tree, oldTree)
		},
	})

	const unassignBranchTag = useMutation({
		onMutate(req: BranchTagRequest) {
			if (!isXid(req.documentId) || !isXid(req.branchId) || !isXid(req.tagId)) {
				// optimisticInserts use nanoid
				return
			}

			const oldTree = clone(
				queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
			)
			const newTree = clone(oldTree) ?? []

			// the tree lists a document under a tag by its default branch, so
			// the row only goes when that is the branch losing the tag
			const tag = newTree.find((t) => t.id === req.tagId)
			if (tag?.documents) {
				const documents = tag.documents.filter(
					(doc) =>
						doc.id !== req.documentId || doc.defaultBranchId !== req.branchId,
				)

				if (documents.length !== tag.documents.length) {
					tag.documents = documents

					queryCache.setQueryData(TAG_QUERY_KEYS.tree, newTree)
					queryCache.cancelQueries({ key: TAG_QUERY_KEYS.tree })
				}
			}

			const branchKey = TAG_QUERY_KEYS.branch(req.branchId)
			const oldBranchTags = clone(
				queryCache.getQueryData<BranchTagsResponse>(branchKey),
			)
			const newBranchTags = oldBranchTags?.filter((id) => id !== req.tagId)

			if (newBranchTags) {
				queryCache.setQueryData(branchKey, newBranchTags)
				queryCache.cancelQueries({ key: branchKey })
			}

			return { newTree, oldTree, newBranchTags, oldBranchTags }
		},
		mutation: async (req: BranchTagRequest) => {
			if (!isXid(req.documentId) || !isXid(req.branchId) || !isXid(req.tagId)) {
				// optimisticInserts use nanoid
				return
			}

			await $coreAPIClient(
				`/api/documents/${req.documentId}/branches/${req.branchId}/tags/${req.tagId}`,
				{
					method: "DELETE",
				},
			)
		},
		async onSuccess(_data, req) {
			if (!isXid(req.documentId) || !isXid(req.branchId) || !isXid(req.tagId)) {
				return
			}

			await queryCache.invalidateQueries({ key: TAG_QUERY_KEYS.tree })
			await queryCache.invalidateQueries({
				key: TAG_QUERY_KEYS.branch(req.branchId),
			})
		},
		onError(_err, req, { oldTree, newTree, oldBranchTags, newBranchTags }) {
			rollbackBranchTags(req.branchId, oldBranchTags, newBranchTags)

			const cachedTree = queryCache.getQueryData(TAG_QUERY_KEYS.tree)
			if (!isDeepEqual(newTree, cachedTree)) {
				return
			}

			// rollback
			queryCache.setQueryData(TAG_QUERY_KEYS.tree, oldTree)
		},
	})

	// rollbackBranchTags restores a branch's cached tag list after a failed
	// mutation, unless something else has written it since
	function rollbackBranchTags(
		branchId: string,
		oldBranchTags: BranchTagsResponse | undefined,
		newBranchTags: BranchTagsResponse | undefined,
	) {
		if (!newBranchTags) {
			return
		}

		const branchKey = TAG_QUERY_KEYS.branch(branchId)
		if (!isDeepEqual(newBranchTags, queryCache.getQueryData(branchKey))) {
			return
		}

		queryCache.setQueryData(branchKey, oldBranchTags)
	}

	// updateTagTreeDocumentCache carries a document's live name and icon into
	// the tag tree, which holds its own copy of every row it lists. A
	// document sits under as many tags as it carries, so every one of them
	// is walked rather than stopping at the first hit.
	function updateTagTreeDocumentCache(
		id: string,
		data: {
			name: string
			icon: string
			protected: boolean
		},
	) {
		const tree = clone(
			queryCache.getQueryData<TagTreeResponse>(TAG_QUERY_KEYS.tree),
		)
		if (!tree) {
			return
		}

		const walkDocuments = (elems: DocumentTreeElement[]) => {
			for (const elem of elems) {
				if (elem.id === id) {
					elem.documentName = data.name
					elem.icon = data.icon
					elem.protected = data.protected
				}

				if (elem.children) {
					walkDocuments(elem.children)
				}
			}
		}

		tree.forEach((tag) => {
			if (tag.documents) {
				walkDocuments(tag.documents)
			}
		})

		queryCache.setQueryData(TAG_QUERY_KEYS.tree, tree)
	}

	return {
		fetchTagTree,
		updateTagTreeDocumentCache,
		updateTagTree,
		createTag,
		updateTag,
		updateTagVisibility,
		deleteTag,
		useFetchBranchTags,
		assignBranchTag,
		unassignBranchTag,
	}
}

// findDocument walks a document tree depth-first and returns the element
// carrying the given id.
function findDocument(
	elems: DocumentTreeElement[],
	id: string,
): DocumentTreeElement | null {
	for (const elem of elems) {
		if (elem.id === id) {
			return elem
		}

		if (elem.children) {
			const found = findDocument(elem.children, id)
			if (found) {
				return found
			}
		}
	}

	return null
}
