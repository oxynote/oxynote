export const ACCESS_QUERY_KEYS = {
	resources: ["access", "resources"] as const,
}

export default function () {
	const { $coreAPIClient } = useNuxtApp()
	const { canRoleManage } = useAuthSession()

	// the server decides canEdit from the caller's role, so a role change
	// reads the list again. The old list stays until the new one loads,
	// because an empty list would hide nothing.
	const fetchResourceManagers = useQuery({
		key: () => [...ACCESS_QUERY_KEYS.resources, canRoleManage.value],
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

	return { fetchResourceManagers, canManage }
}
