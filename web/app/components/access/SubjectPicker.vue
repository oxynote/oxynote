<script lang="ts" setup>
import type { ListedSubject } from "./subject"

const props = defineProps<{
	// who can still be added. A subject leaves the list once it is added.
	subjects: ListedSubject[]
	placeholder: string
	// a search field that spans the row takes the place of the trigger slot
	fill?: boolean
	disabled?: boolean
	labelledby?: string
}>()
const emit = defineEmits<{
	(e: "select", subject: ListedSubject): void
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
			label: "access.teams-group",
			subjects: matching.filter((s) => s.type === "group"),
		},
		{
			type: "user" as const,
			label: "access.people-group",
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

// the list stays open, so several subjects can be added in a row
function selectSubject(event: Event, subject: ListedSubject) {
	event.preventDefault()
	emit("select", subject)
}
</script>
<template>
	<ShadcnUiCombobox
		v-if="props.fill"
		ignore-filter
		open-on-click
		:disabled="props.disabled"
		@update:open="onOpenChange"
	>
		<ShadcnUiComboboxAnchor
			class="h-8 gap-1.5 rounded-md border border-input px-2.5 has-[input:disabled]:opacity-50"
		>
			<Icon
				name="mingcute:search-line"
				class="size-4 shrink-0 text-muted-foreground"
			/>
			<!--
				a menu around the field takes ArrowLeft and ArrowRight for its own
				navigation, so they stop here and only move the caret
			-->
			<ShadcnUiComboboxInput
				v-model="query"
				:placeholder="props.placeholder"
				:aria-labelledby="props.labelledby"
				@keydown.left.stop
				@keydown.right.stop
			/>
		</ShadcnUiComboboxAnchor>
		<ShadcnUiComboboxList inside-modal>
			<ShadcnUiComboboxGroup
				v-for="group in groups"
				:key="group.type"
				:heading="showGroupLabels ? $t(group.label) : undefined"
			>
				<ShadcnUiComboboxItem
					v-for="subject in group.subjects"
					:key="subject.id"
					:value="`${subject.type}-${subject.id}`"
					:disabled="subject.empty"
					@select="selectSubject($event, subject)"
				>
					<AccessSubjectAvatar :subject="subject" />
					<div class="flex min-w-0 flex-col">
						<span class="truncate text-sm">{{ subject.name }}</span>
						<span class="truncate text-xs text-muted-foreground">
							{{ subject.description }}
						</span>
					</div>
				</ShadcnUiComboboxItem>
			</ShadcnUiComboboxGroup>
			<div
				v-if="!groups.length"
				class="px-2 py-1.25 text-xs text-muted-foreground"
			>
				{{ $t("access.no-results") }}
			</div>
		</ShadcnUiComboboxList>
	</ShadcnUiCombobox>
	<ShadcnUiDropdownMenu v-else @update:open="onOpenChange">
		<ShadcnUiDropdownMenuTrigger as-child>
			<slot />
		</ShadcnUiDropdownMenuTrigger>
		<ShadcnUiDropdownMenuContent
			side="bottom"
			align="end"
			class="w-72"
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
						:disabled="subject.empty"
						@select="(event: Event) => event.preventDefault()"
						@click="emit('select', subject)"
					>
						<AccessSubjectAvatar :subject="subject" />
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
				{{ $t("access.no-results") }}
			</div>
		</ShadcnUiDropdownMenuContent>
	</ShadcnUiDropdownMenu>
</template>
