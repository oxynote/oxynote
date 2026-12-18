// a person or a team as the access lists show it
export interface ListedSubject {
	type: AccessSubject["type"]
	id: string
	name: string
	// the email of a person, or the size of a team
	description: string
	image?: string | null
	// a team without anyone in the workspace gives no one access
	empty?: boolean
}

// the workspace's people and teams as subjects
export function useListedSubjects() {
	const { fetchOrganization } = useAuthSession()
	const { fetchAccessGroups } = useAccessGroupAPI()
	const { t } = useI18n({ useScope: "global" })

	const people = computed<ListedSubject[]>(
		() =>
			fetchOrganization.state.value.data?.data?.members.map((m) => ({
				type: "user",
				id: m.userId,
				name: m.user.name,
				description: m.user.email,
				image: m.user.image,
			})) ?? [],
	)
	// a person who left the workspace is not counted in their teams
	const teams = computed<ListedSubject[]>(
		() =>
			fetchAccessGroups.data.value?.map((g) => {
				const count = people.value.filter((p) =>
					g.userIds.includes(p.id),
				).length

				return {
					type: "group",
					id: g.id,
					name: g.name,
					image: g.image,
					description: t("access.team-description", { count: count }),
					empty: count === 0,
				}
			}) ?? [],
	)

	// a subject that left the workspace has no entry, so it is skipped
	function resolve(subjects: AccessSubject[]): ListedSubject[] {
		return subjects.flatMap((s) => {
			const found = (s.type === "group" ? teams : people).value.find(
				(candidate) => candidate.id === s.id,
			)

			return found ? [found] : []
		})
	}

	return { people, teams, fetchAccessGroups, resolve }
}
