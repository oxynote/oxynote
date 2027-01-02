<script lang="ts" setup>
import { subDays } from "date-fns"
import FilterListColumn from "./FilterListColumn.vue"
import FilterToolbar from "./FilterToolbar.vue"
import { defaultActivityTimelineFilters } from "./filters"
import { PLACEHOLDER_DAYS } from "./placeholder"

const { t, d } = useI18n({ useScope: "global" })
const now = useNow({
	scheduler: (callback) => useIntervalFn(callback, 60 * 1000),
})

const isDesktop = useMediaQuery("(min-width: 768px)")

const filters = shallowRef(defaultActivityTimelineFilters())
const newestFirst = ref(true)
const days = computed(() => {
	const newest = PLACEHOLDER_DAYS.map((day) => ({
		...day,
		label: dayLabel(day.daysAgo),
	}))

	return newestFirst.value ? newest : newest.reverse()
})

function dayLabel(daysAgo: number) {
	const date = subDays(now.value, daysAgo)

	switch (daysAgo) {
		case 0:
			return t("editor.activity-timeline.days.today", {
				date: d(date, "month-day-long"),
			})
		case 1:
			return t("editor.activity-timeline.days.yesterday", {
				date: d(date, "month-day-long"),
			})
		default:
			return d(date, "weekday-month-day")
	}
}
</script>
<template>
	<section
		:aria-label="$t('editor.activity-timeline.title')"
		class="mt-1 mb-12 w-[calc(100%-2.5rem)] lg:w-[calc(100%-6.25rem)]"
	>
		<!--
		a line of text has empty space above its letters. The top margin is as
		tall as that space, so the filters start where the letters of the
		content's first line do
		-->
		<FilterToolbar
			v-model:filters="filters"
			v-model:newest-first="newestFirst"
		/>
		<div class="flex items-start gap-10 pt-2.5">
			<div class="relative min-w-0 flex-1">
				<div
					aria-hidden="true"
					class="absolute top-13 bottom-3 left-3.5 w-px bg-border"
				/>
				<section v-for="day in days" :key="day.daysAgo">
					<h3
						class="py-4 pl-10 text-2xs font-semibold tracking-wide text-muted-foreground/70 uppercase"
					>
						{{ day.label }}
					</h3>
					<div
						v-for="(width, index) in day.rowWidths"
						:key="index"
						aria-hidden="true"
						class="flex items-center gap-3 py-1.25"
					>
						<div class="relative size-7 shrink-0 rounded-full bg-background">
							<ShadcnUiSkeleton class="size-full rounded-full" />
						</div>
						<ShadcnUiSkeleton :class="['h-3.5', width]" />
					</div>
				</section>
			</div>
			<div
				v-show="isDesktop"
				class="sticky top-[calc(var(--document-header-height)+theme(spacing.4))] mt-1.5 max-h-[calc(100dvh-var(--document-header-height)-theme(spacing.8))] w-54 shrink-0 overflow-y-auto"
			>
				<FilterListColumn v-model="filters" />
			</div>
		</div>
	</section>
</template>
