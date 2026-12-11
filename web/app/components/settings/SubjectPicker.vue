<script lang="ts" setup>
import type { SettingsSubject } from "./subject"

const props = defineProps<{
	// who can still be added. A subject leaves the list once it is added.
	subjects: SettingsSubject[]
	placeholder: string
	// the list takes the width of a trigger that spans the row
	fill?: boolean
}>()
const emit = defineEmits<{
	(e: "select", subject: SettingsSubject): void
}>()

const query = ref("")
const groups = computed(() => {
	const needle = query.value.trim().toLowerCase()
	const matching = props.subjects.filter(
		(s) =>
			!needle ||
			s.name.toLowerCase().includes(needle) ||
			(s.type === "user" && s.description.toLowerCase().includes(needle)),
	)

	return [
		{
			type: "group" as const,
			label: "settings.workspace.editors.teams-group",
			subjects: matching.filter((s) => s.type === "group"),
		},
		{
			type: "user" as const,
			label: "settings.workspace.editors.people-group",
			subjects: matching.filter((s) => s.type === "user"),
		},
	].filter((group) => group.subjects.length > 0)
})
// a list of people alone needs no heading
const showGroupLabels = computed(() =>
	props.subjects.some((s) => s.type === "group"),
)

// a closed picker forgets its search
function onOpenChange(open: boolean) {
	if (!open) {
		query.value = ""
	}
}
</script>
<template>
	<ShadcnUiDropdownMenu @update:open="onOpenChange">
		<ShadcnUiDropdownMenuTrigger as-child>
			<slot />
		</ShadcnUiDropdownMenuTrigger>
		<ShadcnUiDropdownMenuContent
			side="bottom"
			:align="props.fill ? 'start' : 'end'"
			:class="props.fill ? 'w-(--reka-dropdown-menu-trigger-width)' : 'w-72'"
			inside-modal
		>
			<ShadcnUiInput
				v-model="query"
				:placeholder="props.placeholder"
				class="h-[1.775rem] border-none bg-muted px-2 text-2sm md:text-2sm"
				disable-focus-effect
			/>
			<ShadcnUiDropdownMenuSeparator />
			<div v-if="groups.length" class="max-h-64 overflow-y-auto">
				<template v-for="group in groups" :key="group.type">
					<ShadcnUiDropdownMenuLabel
						v-if="showGroupLabels"
						class="text-xs font-medium text-muted-foreground"
					>
						{{ $t(group.label) }}
					</ShadcnUiDropdownMenuLabel>
					<ShadcnUiDropdownMenuItem
						v-for="subject in group.subjects"
						:key="subject.id"
						@select="(event: Event) => event.preventDefault()"
						@click="emit('select', subject)"
					>
						<SettingsSubjectAvatar :subject="subject" />
						<div class="flex min-w-0 flex-col">
							<span class="truncate text-sm">{{ subject.name }}</span>
							<span class="truncate text-xs text-muted-foreground">
								{{ subject.description }}
							</span>
						</div>
					</ShadcnUiDropdownMenuItem>
				</template>
			</div>
			<div v-else class="px-2 py-1.25 text-xs text-muted-foreground">
				{{ $t("settings.teams.no-results") }}
			</div>
		</ShadcnUiDropdownMenuContent>
	</ShadcnUiDropdownMenu>
</template>
