<script lang="ts" setup>
import { useListedSubjects } from "~/components/access/subject"
import TeamPage from "./TeamPage.vue"

const MAX_VISIBLE_PEOPLE = 4

const emit = defineEmits<{
	(event: "back" | "team-creation"): void
	(event: "team-deletion", team: AccessGroup): void
}>()

const { canRoleManage } = useAuthSession()
const { fetchAccessGroups } = useAccessGroupAPI()
const { people } = useListedSubjects()
const isDesktop = useMediaQuery("(min-width: 768px)")

const openTeamId = ref<string | null>(null)
const teams = computed(() => fetchAccessGroups.data.value ?? [])
// a team deleted while open closes its page
const openTeam = computed(() =>
	teams.value.find((team) => team.id === openTeamId.value),
)

// a person who left the workspace has no entry, so they are not counted
function teamPeople(team: AccessGroup) {
	return people.value.filter((p) => team.userIds.includes(p.id))
}
</script>
<template>
	<div>
		<SettingsPage
			:title="$t('settings.teams.title')"
			:description="$t('settings.teams.description')"
			:inert="openTeam ? true : undefined"
			@back="emit('back')"
		>
			<template v-if="isDesktop && canRoleManage" #action>
				<ShadcnUiButton
					type="button"
					variant="ghost-plain"
					size="custom"
					class="h-7 gap-1.5 p-0 text-sm"
					@click="emit('team-creation')"
				>
					<Icon name="mingcute:add-line" class="size-4" />
					{{ $t("settings.teams.new-button") }}
				</ShadcnUiButton>
			</template>
			<SettingsSectionLabel :count="teams.length">
				{{ $t("settings.teams.list-label") }}
				<template v-if="!isDesktop && canRoleManage" #action>
					<ShadcnUiButton
						type="button"
						variant="ghost-plain"
						size="custom"
						class="h-7 gap-1.5 p-0 text-sm"
						@click="emit('team-creation')"
					>
						<Icon name="mingcute:add-line" class="size-4" />
						{{ $t("settings.teams.new-button") }}
					</ShadcnUiButton>
				</template>
			</SettingsSectionLabel>
			<SettingsCard v-if="!teams.length">
				<div class="text-sm">{{ $t("settings.teams.empty-title") }}</div>
				<div class="text-2sm text-muted-foreground">
					{{ $t("settings.teams.empty-description") }}
				</div>
			</SettingsCard>
			<div
				v-else
				class="flex flex-col overflow-hidden rounded-md border bg-muted/50"
			>
				<template v-for="(team, index) in teams" :key="team.id">
					<div v-if="index > 0" class="mx-4 h-px bg-border" />
					<button
						type="button"
						class="flex cursor-pointer items-center justify-between gap-4 px-4 py-3 text-left transition-colors duration-150 hover:bg-accent/50 active:bg-accent"
						@click="openTeamId = team.id"
					>
						<div class="flex min-w-0 items-center gap-2">
							<AccessSubjectAvatar
								:subject="{
									type: 'group',
									id: team.id,
									name: team.name,
									image: team.image,
								}"
								class="size-8"
							/>
							<div class="flex min-w-0 flex-col">
								<div class="truncate text-sm">{{ team.name }}</div>
								<div class="truncate text-2sm text-muted-foreground">
									{{
										$t("settings.teams.people-count", {
											count: teamPeople(team).length,
										})
									}}
								</div>
							</div>
						</div>
						<div class="flex shrink-0 items-center gap-2 md:gap-4">
							<div v-if="isDesktop" class="flex items-center">
								<ul class="flex -space-x-1.5">
									<li
										v-for="person in teamPeople(team).slice(
											0,
											MAX_VISIBLE_PEOPLE,
										)"
										:key="person.id"
										class="rounded-full border border-background"
									>
										<AccessSubjectAvatar :subject="person" class="size-5.5" />
									</li>
								</ul>
								<span
									v-if="teamPeople(team).length > MAX_VISIBLE_PEOPLE"
									class="ml-1.5 text-2sm text-muted-foreground"
								>
									{{
										$t("settings.teams.more-people", {
											count: teamPeople(team).length - MAX_VISIBLE_PEOPLE,
										})
									}}
								</span>
							</div>
							<SettingsDateColumn
								v-if="isDesktop"
								:label="$t('settings.teams.created-label')"
								:date="team.createdAt"
							/>
							<Icon
								name="mingcute:right-line"
								class="size-4 shrink-0 text-muted-foreground"
							/>
						</div>
					</button>
				</template>
			</div>
		</SettingsPage>
		<Transition v-bind="defaultTransitionProps">
			<TeamPage
				v-if="openTeam"
				:key="openTeam.id"
				:team="openTeam"
				class="absolute inset-0 bg-background"
				@back="openTeamId = null"
				@team-deletion="(team: AccessGroup) => emit('team-deletion', team)"
			/>
		</Transition>
	</div>
</template>
