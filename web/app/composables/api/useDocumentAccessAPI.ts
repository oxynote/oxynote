import isDeepEqual from "fast-deep-equal"
import type {
	AccessGroup,
	DocumentAccessRules,
	DocumentAccessRulesRequest,
	DocumentGrant,
	DocumentMaintainersResponse,
} from "~/utils"
import { DOCUMENT_QUERY_KEYS } from "./useDocumentAPI"

export const DOCUMENT_ACCESS_QUERY_KEYS = {
	rules: (docId: string) => ["documents", docId, "access", "rules"] as const,
}

const DOCUMENT_ACCESS_MUTATION_KEYS = {
	rules: ["documents", "access", "rules"] as const,
}

// what a person was given on a document that missed an admin or a maintainer
interface DocumentClaim {
	admin: boolean
	maintainer: boolean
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

	// the rules are read fresh, because a notice can be acted on long after
	// they were last read. A document that lost its own rules since then is
	// left alone, so that it keeps inheriting.
	async function fetchOwnRules(docId: string) {
		const rules = await $coreAPIClient<
			Omit<DocumentAccessRules, "grants"> & {
				grants: DocumentAccessRules["grants"] | null
			}
		>(`/api/documents/${docId}/access/rules`, {
			method: "GET",
		})
		if (rules.sourceDocumentId !== docId) {
			throw new Error("document has no own rules")
		}

		if (!rules.canManage) {
			throw new Error("reader cannot manage the rules")
		}

		return { everyone: rules.everyone, grants: rules.grants ?? [] }
	}

	async function fetchGroups() {
		return await $coreAPIClient<AccessGroup[]>(`/api/access-groups`, {
			method: "GET",
		})
	}

	async function saveRules(docId: string, req: DocumentAccessRulesRequest) {
		await $coreAPIClient(`/api/documents/${docId}/access/rules`, {
			method: "PUT",
			body: req,
		})
	}

	// core refuses rules without an admin, so a document that has none makes
	// the person its admin too. The answer says what the person was given, or
	// null when they already maintain the document.
	const becomeDocumentMaintainer = useMutation({
		mutation: async ({
			docId,
			userId,
		}: {
			docId: string
			userId: string
		}): Promise<DocumentClaim | null> => {
			const rules = await fetchOwnRules(docId)

			// a save resets every open editor on the document, so a person who
			// already maintains it is not saved again
			const maintainerIds = await $coreAPIClient<DocumentMaintainersResponse>(
				`/api/documents/${docId}/maintainers`,
				{ method: "GET" },
			)
			if (maintainerIds.includes(userId)) {
				return null
			}

			const groups = await fetchGroups()
			if (!hasDocumentAdmin(rules.grants, groups)) {
				await saveRules(docId, {
					everyone: rules.everyone,
					grants: withOwnAdmin(rules.grants, userId, true),
				})

				return { admin: true, maintainer: true }
			}

			const teamIds = groups
				.filter((group) => group.userIds.includes(userId))
				.map((group) => group.id)
			const grants = withMaintainer(rules.grants, userId, teamIds)

			await saveRules(docId, { everyone: rules.everyone, grants: grants })

			return {
				admin:
					ownRole(rules.grants, userId) !== "admin" &&
					ownRole(grants, userId) === "admin",
				maintainer: true,
			}
		},
		async onSuccess(_data, { docId }) {
			await invalidateAfterChange(docId)
		},
	})

	// core refuses rules without a maintainer, so a document that has none
	// makes the person its maintainer too. The answer says what the person was
	// given, or null when the document has an admin again.
	const becomeDocumentAdmin = useMutation({
		mutation: async ({
			docId,
			userId,
		}: {
			docId: string
			userId: string
		}): Promise<DocumentClaim | null> => {
			const rules = await fetchOwnRules(docId)
			const groups = await fetchGroups()
			if (hasDocumentAdmin(rules.grants, groups)) {
				return null
			}

			const maintainer = !hasDocumentMaintainer(rules.grants, groups)

			await saveRules(docId, {
				everyone: rules.everyone,
				grants: withOwnAdmin(rules.grants, userId, maintainer),
			})

			return { admin: true, maintainer: maintainer }
		},
		async onSuccess(_data, { docId }) {
			await invalidateAfterChange(docId)
		},
	})

	// reads the cached rules of the document again, or of every document
	// without one. Rules that nothing shows are read too, so a panel opens on
	// the current rules. A read during a save could undo the save on screen,
	// and the save reads the rules itself.
	async function refetchDocumentAccessRules(docId: string | null) {
		const saving = mutationCache.getEntries({
			key: DOCUMENT_ACCESS_MUTATION_KEYS.rules,
			predicate: (entry) => entry.asyncStatus.value === "loading",
		})
		if (saving.length) {
			return
		}

		await queryCache.invalidateQueries(
			docId
				? { key: DOCUMENT_ACCESS_QUERY_KEYS.rules(docId), exact: true }
				: {
						key: ["documents"],
						predicate: (entry) =>
							entry.key[2] === "access" && entry.key[3] === "rules",
					},
			"all",
		)
	}

	// the rules decide the roles in the document tree and the document's
	// maintainers, so both are read again with the rules. A read can fail
	// after a save that took the reader's own access, but the save still
	// stands.
	async function invalidateAfterChange(docId: string) {
		await Promise.allSettled([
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
		refetchDocumentAccessRules,
		resetDocumentAccessRules,
		becomeDocumentMaintainer,
		becomeDocumentAdmin,
	}
}

function ownRole(grants: DocumentGrant[], userId: string) {
	return grants.find(
		(grant) => grant.subject.type === "user" && grant.subject.id === userId,
	)?.role
}

// withOwnAdmin makes the person an admin through a grant of their own. Core
// refuses a second grant for the same person, so an existing one is raised.
function withOwnAdmin(
	grants: DocumentGrant[],
	userId: string,
	maintainer: boolean,
): DocumentGrant[] {
	const own = grants.find(
		(grant) => grant.subject.type === "user" && grant.subject.id === userId,
	)
	if (own) {
		return grants.map((grant) =>
			grant === own
				? {
						...grant,
						role: "admin",
						maintainer: grant.maintainer || maintainer,
					}
				: grant,
		)
	}

	return [
		...grants,
		{
			subject: { type: "user", id: userId },
			role: "admin",
			maintainer: maintainer,
		},
	]
}

// withMaintainer makes the person a maintainer without raising their role.
// A maintainer must be an editor or an admin. The person's own grant is
// used first, then a team they belong to. An admin with neither can only be
// an owner, so only an owner gets a grant of their own.
function withMaintainer(
	grants: DocumentGrant[],
	userId: string,
	teamIds: string[],
): DocumentGrant[] {
	const own = grants.find(
		(grant) => grant.subject.type === "user" && grant.subject.id === userId,
	)
	if (own && own.role !== "viewer") {
		return grants.map((grant) =>
			grant === own ? { ...grant, maintainer: true } : grant,
		)
	}

	const teams = grants.filter(
		(grant) =>
			grant.subject.type === "group" &&
			teamIds.includes(grant.subject.id) &&
			grant.role !== "viewer",
	)
	const team = teams.find((grant) => grant.role === "admin") ?? teams[0]
	if (team) {
		const maintainerIds = [...(team.options?.maintainerIds ?? []), userId]

		return grants.map((grant) =>
			grant === team
				? { ...grant, options: { maintainerIds: maintainerIds } }
				: grant,
		)
	}

	// only an owner gets here, and their own grant can only be a viewer one.
	// Core refuses a second grant for the same person, so this one is raised.
	if (own) {
		return grants.map((grant) =>
			grant === own ? { ...grant, role: "admin", maintainer: true } : grant,
		)
	}

	return [
		...grants,
		{ subject: { type: "user", id: userId }, role: "admin", maintainer: true },
	]
}
