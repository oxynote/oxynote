import isDeepEqual from "fast-deep-equal"
import type {
	AccessResource,
	ResourceManagers,
	ResourceManagersUpdateRequest,
} from "~/utils"

export const ACCESS_QUERY_KEYS = {
	resources: ["access", "resources"] as const,
	groups: ["access", "groups"] as const,
}

const ACCESS_MUTATION_KEYS = {
	managers: ["access", "resources", "managers"] as const,
}

export default function () {
	const { $coreAPIClient } = useNuxtApp()
	const queryCache = useQueryCache()
	const mutationCache = useMutationCache()
	const { canRoleManage } = useAuthSession()

	// the server decides canEdit from the caller's role, so a role change
	// reads the list again. The old list stays until the new one loads,
	// because an empty list would hide nothing.
	const resourcesKey = computed(() => [
		...ACCESS_QUERY_KEYS.resources,
		canRoleManage.value,
	])
	const fetchResourceManagers = useQuery({
		key: () => resourcesKey.value,
		query: async () => {
			return await $coreAPIClient<ResourceManagers[]>(`/api/access/resources`, {
				method: "GET",
			})
		},
		placeholderData: (previous) => previous,
		refetchOnMount: false,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 3 * 60 * 1000, // 3mins
		autoRefetch: true,
	})

	// the managers are saved as a whole list, so each change builds on the
	// cached list that holds the changes still in flight
	const updateResourceManagers = useMutation({
		key: ACCESS_MUTATION_KEYS.managers,
		onMutate({
			resource,
			req,
		}: {
			resource: AccessResource
			req: ResourceManagersUpdateRequest
		}) {
			const key = resourcesKey.value
			const oldResources = clone(
				queryCache.getQueryData<ResourceManagers[]>(key),
			)
			if (!oldResources) {
				return { key, oldResources, newResources: undefined }
			}

			const newResources = oldResources.map((r) =>
				r.resource === resource ? { ...r, managers: req.managers } : r,
			)

			queryCache.setQueryData(key, newResources)
			queryCache.cancelQueries({ key })

			return { key, oldResources, newResources }
		},
		mutation: async ({
			resource,
			req,
		}: {
			resource: AccessResource
			req: ResourceManagersUpdateRequest
		}) => {
			await $coreAPIClient(`/api/access/resources/${resource}`, {
				method: "PUT",
				body: req,
			})
		},
		async onSuccess() {
			// a refetch now could answer before a later save lands, and undo
			// that save on screen. The last save to finish reads the list.
			const saving = mutationCache.getEntries({
				key: ACCESS_MUTATION_KEYS.managers,
				predicate: (entry) => entry.asyncStatus.value === "loading",
			})
			if (saving.length > 1) {
				return
			}

			await queryCache.invalidateQueries({
				key: [...ACCESS_QUERY_KEYS.resources],
			})
		},
		// restore the list, unless the change left it alone or something else
		// has written it since
		onError(_err, _req, { key, oldResources, newResources }) {
			if (!newResources) {
				return
			}

			if (!isDeepEqual(newResources, queryCache.getQueryData(key))) {
				return
			}

			queryCache.setQueryData(key, oldResources)
		},
	})

	// an owner manages every resource, and a member those they are listed
	// for. Until the list loads, or if it fails, nothing is hidden. This is
	// safe because the server checks each request anyway.
	function canManage(resource: AccessResource) {
		return computed(() => {
			const resources = fetchResourceManagers.data.value

			return (
				canRoleManage.value ||
				!resources ||
				resources.some((r) => r.resource === resource && r.canEdit)
			)
		})
	}

	return {
		fetchResourceManagers,
		updateResourceManagers,
		canManage,
	}
}
