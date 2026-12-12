import isDeepEqual from "fast-deep-equal"
import type { DocumentAccessRules, DocumentAccessRulesRequest } from "~/utils"
import { DOCUMENT_QUERY_KEYS } from "./useDocumentAPI"

export const DOCUMENT_ACCESS_QUERY_KEYS = {
	rules: (docId: string) => ["documents", docId, "access", "rules"] as const,
}

const DOCUMENT_ACCESS_MUTATION_KEYS = {
	rules: ["documents", "access", "rules"] as const,
}

export default function () {
	const { $coreAPIClient } = useNuxtApp()
	const queryCache = useQueryCache()
	const mutationCache = useMutationCache()

	function useFetchDocumentAccessRules(
		docIdRef: MaybeRefOrGetter<string | null | undefined>,
		enabledRef: MaybeRefOrGetter<boolean>,
	) {
		return useQuery({
			key: () => DOCUMENT_ACCESS_QUERY_KEYS.rules(toValue(docIdRef) || ""),
			query: async () => {
				const docId = toValue(docIdRef)
				if (!docId) {
					return null
				}

				const rules = await $coreAPIClient<
					Omit<DocumentAccessRules, "grants"> & {
						grants: DocumentAccessRules["grants"] | null
					}
				>(`/api/documents/${docId}/access/rules`, {
					method: "GET",
				})

				// core answers null for a document without grants
				return { ...rules, grants: rules.grants ?? [] }
			},
			enabled: () => !!toValue(docIdRef) && toValue(enabledRef),
			refetchOnMount: false,
			refetchOnWindowFocus: false,
			refetchOnReconnect: false,
			staleTime: 3 * 60 * 1000, // 3mins
			autoRefetch: true,
		})
	}

	// the rules are saved as a whole, so each change builds on the cached
	// rules that hold the changes still in flight. A saved document has its own
	// rules from then on.
	const updateDocumentAccessRules = useMutation({
		key: DOCUMENT_ACCESS_MUTATION_KEYS.rules,
		onMutate({
			docId,
			req,
		}: {
			docId: string
			req: DocumentAccessRulesRequest
		}) {
			const key = DOCUMENT_ACCESS_QUERY_KEYS.rules(docId)
			const oldRules = clone(queryCache.getQueryData<DocumentAccessRules>(key))
			if (!oldRules) {
				return { key, oldRules, newRules: undefined }
			}

			const newRules: DocumentAccessRules = {
				...oldRules,
				...clone(req),
				sourceDocumentId: docId,
				inherited: false,
			}

			queryCache.setQueryData(key, newRules)
			queryCache.cancelQueries({ key })

			return { key, oldRules, newRules }
		},
		mutation: async ({
			docId,
			req,
		}: {
			docId: string
			req: DocumentAccessRulesRequest
		}) => {
			await $coreAPIClient(`/api/documents/${docId}/access/rules`, {
				method: "PUT",
				body: req,
			})
		},
		async onSuccess(_data, { docId }) {
			// a refetch now could answer before a later save lands, and undo
			// that save on screen. The last save to finish reads the rules.
			const saving = mutationCache.getEntries({
				key: DOCUMENT_ACCESS_MUTATION_KEYS.rules,
				predicate: (entry) => entry.asyncStatus.value === "loading",
			})
			if (saving.length > 1) {
				return
			}

			await invalidateAfterChange(docId)
		},
		// restore the rules, unless the change left them alone or something
		// else has written them since
		onError(_err, _req, { key, oldRules, newRules }) {
			if (!newRules) {
				return
			}

			if (!isDeepEqual(newRules, queryCache.getQueryData(key))) {
				return
			}

			queryCache.setQueryData(key, oldRules)
		},
	})

	// the document follows its parent's rules again. They are not known here, so
	// nothing changes on screen before the server answers.
	const resetDocumentAccessRules = useMutation({
		mutation: async ({ docId }: { docId: string }) => {
			await $coreAPIClient(`/api/documents/${docId}/access/rules`, {
				method: "DELETE",
			})
		},
		async onSuccess(_data, { docId }) {
			await invalidateAfterChange(docId)
		},
	})

	// the rules decide the roles in the document tree and the document's
	// maintainers, so both are read again with the rules
	async function invalidateAfterChange(docId: string) {
		await Promise.all([
			queryCache.invalidateQueries({
				key: DOCUMENT_ACCESS_QUERY_KEYS.rules(docId),
			}),
			queryCache.invalidateQueries({ key: DOCUMENT_QUERY_KEYS.root }),
			queryCache.invalidateQueries({
				key: DOCUMENT_QUERY_KEYS.documentMaintainers(docId),
			}),
		])
	}

	return {
		useFetchDocumentAccessRules,
		updateDocumentAccessRules,
		resetDocumentAccessRules,
	}
}
