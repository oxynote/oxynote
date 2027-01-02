<script lang="ts" setup>
import {
	type DateValue,
	getLocalTimeZone,
	today,
} from "@internationalized/date"
import FilterButton from "./FilterButton.vue"
import FilterListColumn from "./FilterListColumn.vue"
import {
	ACTIVITY_TIMELINE_TYPES,
	type ActivityTimelineFilters,
	type ActivityTimelineType,
	defaultActivityTimelineFilters,
	hasActivityTimelineFilters,
} from "./filters"

const MAX_NAMED_TYPES = 2

const filters = defineModel<ActivityTimelineFilters>("filters", {
	required: true,
})
const newestFirst = defineModel<boolean>("newestFirst", { required: true })

const { t, d } = useI18n({ useScope: "global" })
const { fetchOrganization } = useAuthSession()
const isDesktop = useMediaQuery("(min-width: 768px)")

const people = computed(
	() =>
		fetchOrganization.state.value.data?.data?.members.map((m) => ({
			type: "user" as const,
			id: m.userId,
			name: m.user.name,
			image: m.user.image,
		})) ?? [],
)
const selectedTypesText = computed(() => {
	const selected = ACTIVITY_TIMELINE_TYPES.filter((type) =>
		filters.value.types.includes(type),
	)
	if (!selected.length) {
		return t("editor.activity-timeline.filters.type.any")
	}

	if (selected.length > MAX_NAMED_TYPES) {
		return t("editor.activity-timeline.filters.type.count", {
			count: selected.length,
		})
	}

	return selected
		.map((type) => t(`editor.activity-timeline.filters.type.options.${type}`))
		.join(", ")
})
const selectedPersonText = computed(
	() =>
		people.value.find((person) => person.id === filters.value.personId)?.name ??
		t("editor.activity-timeline.filters.person.any"),
)
const selectedDatesText = computed(() => {
	const { from, to } = filters.value
	if (from && to) {
		return t("editor.activity-timeline.filters.date.range", {
			from: formatDate(from),
			to: formatDate(to),
		})
	}

	if (from) {
		return t("editor.activity-timeline.filters.date.since", {
			date: formatDate(from),
		})
	}

	if (to) {
		return t("editor.activity-timeline.filters.date.until", {
			date: formatDate(to),
		})
	}

	return t("editor.activity-timeline.filters.date.any")
})

function formatDate(date: DateValue) {
	const timeZone = getLocalTimeZone()

	return d(
		date.toDate(timeZone),
		date.year === today(timeZone).year ? "month-day-short" : "short",
	)
}

function toggleType(type: ActivityTimelineType) {
	const { types } = filters.value

	filters.value = {
		...filters.value,
		types: types.includes(type)
			? types.filter((other) => other !== type)
			: [...types, type],
	}
}

function selectPerson(personId: string | null) {
	filters.value = { ...filters.value, personId: personId }
}

// a bound picked past the other one moves both to that day
function selectDate(bound: "from" | "to", date: DateValue | undefined) {
	const next = { ...filters.value, [bound]: date }
	if (next.from && next.to && next.from.compare(next.to) > 0) {
		next.from = date
		next.to = date
	}

	filters.value = next
}
</script>
<template>
	<div
		role="group"
		:aria-label="$t('editor.activity-timeline.filters.title')"
		class="flex items-start gap-2 border-b border-border pb-3"
	>
		<div class="flex min-w-0 flex-1 flex-wrap items-center gap-2">
			<ShadcnUiDropdownMenu>
				<ShadcnUiDropdownMenuTrigger as-child>
					<FilterButton
						:label="$t('editor.activity-timeline.filters.type.label')"
						:value="selectedTypesText"
						:active="filters.types.length > 0"
					/>
				</ShadcnUiDropdownMenuTrigger>
				<ShadcnUiDropdownMenuContent
					side="bottom"
					align="start"
					loop
					class="min-w-46"
				>
					<ShadcnUiDropdownMenuItem
						v-for="type in ACTIVITY_TIMELINE_TYPES"
						:key="type"
						role="menuitemcheckbox"
						:aria-checked="filters.types.includes(type)"
						@select.prevent
						@click="toggleType(type)"
					>
						<input
							type="checkbox"
							:checked="filters.types.includes(type)"
							tabindex="-1"
							aria-hidden="true"
							class="pointer-events-none shrink-0"
						/>
						<span class="min-w-0 flex-1 truncate">
							{{ $t(`editor.activity-timeline.filters.type.options.${type}`) }}
						</span>
					</ShadcnUiDropdownMenuItem>
				</ShadcnUiDropdownMenuContent>
			</ShadcnUiDropdownMenu>
			<ShadcnUiDropdownMenu>
				<ShadcnUiDropdownMenuTrigger as-child>
					<FilterButton
						:label="$t('editor.activity-timeline.filters.person.label')"
						:value="selectedPersonText"
						:active="filters.personId !== null"
					/>
				</ShadcnUiDropdownMenuTrigger>
				<ShadcnUiDropdownMenuContent
					side="bottom"
					align="start"
					loop
					class="max-h-[40dvh] w-54"
				>
					<ShadcnUiDropdownMenuItem
						:active="filters.personId === null"
						@click="selectPerson(null)"
					>
						<span class="flex-1">
							{{ $t("editor.activity-timeline.filters.person.any") }}
						</span>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuItem
						v-for="person in people"
						:key="person.id"
						:active="filters.personId === person.id"
						@click="selectPerson(person.id)"
					>
						<AccessSubjectAvatar :subject="person" class="size-5" />
						<span class="min-w-0 flex-1 truncate">{{ person.name }}</span>
					</ShadcnUiDropdownMenuItem>
				</ShadcnUiDropdownMenuContent>
			</ShadcnUiDropdownMenu>
			<ShadcnUiPopover>
				<ShadcnUiPopoverTrigger as-child>
					<FilterButton
						:label="$t('editor.activity-timeline.filters.date.label')"
						:value="selectedDatesText"
						:active="!!filters.from || !!filters.to"
					/>
				</ShadcnUiPopoverTrigger>
				<ShadcnUiPopoverContent
					side="bottom"
					align="start"
					class="flex w-54 flex-col gap-2 p-2"
				>
					<div
						v-for="bound in ['from', 'to'] as const"
						:key="bound"
						role="group"
						:aria-label="$t(`editor.activity-timeline.filters.date.${bound}`)"
						class="flex flex-col gap-1"
					>
						<span class="text-xs text-muted-foreground">
							{{ $t(`editor.activity-timeline.filters.date.${bound}`) }}
						</span>
						<CalendarInput
							:model-value="filters[bound]"
							:placeholder="
								$t('editor.activity-timeline.filters.date.placeholder')
							"
							button-class="w-full px-2 text-2sm"
							button-size="2sm"
							@update:model-value="
								(date: DateValue | undefined) => selectDate(bound, date)
							"
						/>
					</div>
				</ShadcnUiPopoverContent>
			</ShadcnUiPopover>
			<ShadcnUiSheet v-if="!isDesktop">
				<ShadcnUiSheetTrigger as-child>
					<ShadcnUiButton variant="outline" size="2sm" class="font-normal">
						<Icon
							name="mingcute:filter-2-line"
							class="size-3.5 text-muted-foreground"
						/>
						{{ $t("editor.activity-timeline.filters.more") }}
					</ShadcnUiButton>
				</ShadcnUiSheetTrigger>
				<!-- the Done button takes the place of the sheet's own close button -->
				<ShadcnUiSheetContent
					side="bottom"
					class="max-h-[90dvh] overflow-y-auto px-3 pt-4 pb-6 [&>button]:hidden"
				>
					<ShadcnUiSheetHeader
						class="flex-row items-center justify-between gap-2 px-2 py-0"
					>
						<ShadcnUiSheetTitle>
							{{ $t("editor.activity-timeline.filters.more-title") }}
						</ShadcnUiSheetTitle>
						<ShadcnUiSheetDescription class="sr-only">
							{{ $t("editor.activity-timeline.filters.more-description") }}
						</ShadcnUiSheetDescription>
						<ShadcnUiSheetClose as-child>
							<ShadcnUiButton variant="outline" size="2sm">
								{{ $t("editor.activity-timeline.filters.done") }}
							</ShadcnUiButton>
						</ShadcnUiSheetClose>
					</ShadcnUiSheetHeader>
					<FilterListColumn v-model="filters" inside-sheet />
				</ShadcnUiSheetContent>
			</ShadcnUiSheet>
			<ShadcnUiButton
				v-if="hasActivityTimelineFilters(filters)"
				variant="link"
				size="custom"
				class="ml-1 text-2sm font-normal"
				@click="filters = defaultActivityTimelineFilters()"
			>
				{{ $t("editor.activity-timeline.filters.clear") }}
			</ShadcnUiButton>
		</div>
		<ShadcnUiButton
			variant="outline"
			size="2sm"
			class="font-normal max-md:size-7 max-md:px-0"
			@click="newestFirst = !newestFirst"
		>
			<Icon
				:name="
					newestFirst
						? 'mingcute:sort-descending-line'
						: 'mingcute:sort-ascending-line'
				"
				class="size-3.5 text-muted-foreground"
			/>
			<span class="max-md:sr-only">
				{{
					newestFirst
						? $t("editor.activity-timeline.filters.newest-first")
						: $t("editor.activity-timeline.filters.oldest-first")
				}}
			</span>
		</ShadcnUiButton>
	</div>
</template>
