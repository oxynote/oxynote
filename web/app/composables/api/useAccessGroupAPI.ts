import isDeepEqual from "fast-deep-equal"
import type {
	AccessGroup,
	AccessGroupMembersRequest,
	AccessGroupRequest,
} from "~/utils"
import { ACCESS_QUERY_KEYS } from "./useAccessAPI"

const ACCESS_GROUP_MUTATION_KEYS = {
	members: ["access", "groups", "members"] as const,
}

// the access groups of the workspace, which the UI calls teams
export default function () {
	const { $coreAPIClient } = useNuxtApp()
	const queryCache = useQueryCache()
	const mutationCache = useMutationCache()

	const fetchAccessGroups = useQuery({
		key: ACCESS_QUERY_KEYS.groups,
		query: async () => {
			return await $coreAPIClient<AccessGroup[]>(`/api/access-groups`, {
				method: "GET",
			})
		},
		refetchOnMount: false,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 3 * 60 * 1000, // 3mins
		autoRefetch: true,
	})

	// a new group has no members, so its people are set in a second request.
	// It is not shown before the server answers, because the form waits for
	// a taken name anyway.
	const createAccessGroup = useMutation({
		mutation: async (req: AccessGroupRequest) => {
			return await $coreAPIClient<AccessGroup>(`/api/access-groups`, {
				method: "POST",
				body: req,
			})
		},
		onSettled: async () => {
			await queryCache.invalidateQueries({ key: ACCESS_QUERY_KEYS.groups })
		},
	})

	const updateAccessGroup = useMutation({
		onMutate({ id, req }: { id: string; req: AccessGroupRequest }) {
			return editGroup(id, (group) => ({ ...group, name: req.name }))
		},
		mutation: async ({ id, req }: { id: string; req: AccessGroupRequest }) => {
			await $coreAPIClient(`/api/access-groups/${id}`, {
				method: "PUT",
				body: req,
			})
		},
		async onSuccess() {
			await queryCache.invalidateQueries({ key: ACCESS_QUERY_KEYS.groups })
		},
		onError(_err, _req, { oldGroups, newGroups }) {
			rollbackGroups(oldGroups, newGroups)
		},
	})

	// the people are saved as a whole list, so each change builds on the
	// cached list that holds the changes still in flight
	const updateAccessGroupMembers = useMutation({
		key: ACCESS_GROUP_MUTATION_KEYS.members,
		onMutate({ id, req }: { id: string; req: AccessGroupMembersRequest }) {
			return editGroup(id, (group) => ({ ...group, userIds: req.userIds }))
		},
		mutation: async ({
			id,
			req,
		}: {
			id: string
			req: AccessGroupMembersRequest
		}) => {
			await $coreAPIClient(`/api/access-groups/${id}/members`, {
				method: "PUT",
				body: req,
			})
		},
		async onSuccess() {
			// a refetch now could answer before a later save lands, and undo
			// that save on screen. The last save to finish reads the list.
			const saving = mutationCache.getEntries({
				key: ACCESS_GROUP_MUTATION_KEYS.members,
				predicate: (entry) => entry.asyncStatus.value === "loading",
			})
			if (saving.length > 1) {
				return
			}

			await queryCache.invalidateQueries({ key: ACCESS_QUERY_KEYS.groups })
		},
		onError(_err, _req, { oldGroups, newGroups }) {
			rollbackGroups(oldGroups, newGroups)
		},
	})

	const uploadAccessGroupImage = useMutation({
		// no optimistic updates possible here
		mutation: async ({ id, file }: { id: string; file: File }) => {
			const body = new FormData()
			body.append("image", file)

			const response = await $coreAPIClient.raw(
				`/api/access-groups/${id}/image`,
				{
					method: "PUT",
					body,
				},
			)
			const location = response.headers.get("location")

			if (!location) {
				throw new Error("missing location header")
			}

			return location
		},
		onSettled: async () => {
			await queryCache.invalidateQueries({ key: ACCESS_QUERY_KEYS.groups })
		},
	})

	// a deleted group also leaves the managers it was listed in. It is not
	// removed before the server answers, because the server often refuses
	// the last admin or maintainer. The open team page would close and then
	// come back.
	const deleteAccessGroup = useMutation({
		mutation: async (id: string) => {
			await $coreAPIClient(`/api/access-groups/${id}`, {
				method: "DELETE",
			})
		},
		onSettled: async () => {
			await Promise.all([
				queryCache.invalidateQueries({ key: ACCESS_QUERY_KEYS.groups }),
				queryCache.invalidateQueries({
					key: [...ACCESS_QUERY_KEYS.resources],
				}),
			])
		},
	})

	// editGroup caches a copy of the groups with one group edited, and
	// returns it with the groups it replaced, for a rollback. Before the
	// groups load there is nothing to edit.
	function editGroup(id: string, edit: (group: AccessGroup) => AccessGroup) {
		const oldGroups = clone(
			queryCache.getQueryData<AccessGroup[]>(ACCESS_QUERY_KEYS.groups),
		)
		if (!oldGroups) {
			return { oldGroups, newGroups: undefined }
		}

		const newGroups = oldGroups.map((group) =>
			group.id === id ? edit(group) : group,
		)

		queryCache.setQueryData(ACCESS_QUERY_KEYS.groups, newGroups)
		queryCache.cancelQueries({ key: ACCESS_QUERY_KEYS.groups })

		return { oldGroups, newGroups }
	}

	// rollbackGroups restores the cached groups after a failed mutation,
	// unless the mutation left them alone or something else has written
	// them since
	function rollbackGroups(
		oldGroups: AccessGroup[] | undefined,
		newGroups: AccessGroup[] | undefined,
	) {
		if (!newGroups) {
			return
		}

		const cachedGroups = queryCache.getQueryData(ACCESS_QUERY_KEYS.groups)
		if (!isDeepEqual(newGroups, cachedGroups)) {
			return
		}

		queryCache.setQueryData(ACCESS_QUERY_KEYS.groups, oldGroups)
	}

	return {
		fetchAccessGroups,
		createAccessGroup,
		updateAccessGroup,
		updateAccessGroupMembers,
		uploadAccessGroupImage,
		deleteAccessGroup,
	}
}
