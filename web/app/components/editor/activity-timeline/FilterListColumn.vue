<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import type { ActivityTimelineFilters } from "./filters"

interface FilterRow {
	id: string
	label: string
	icon: string
	active: boolean
	onClick: () => void
}

const props = defineProps<{
	insideSheet?: boolean
}>()
const filters = defineModel<ActivityTimelineFilters>({ required: true })

const { t } = useI18n({ useScope: "global" })
const editorStore = useEditorStore()
const { useFetchDocumentBranchesByDocId } = useDocumentAPI()
const fetchBranches = useFetchDocumentBranchesByDocId(
	() => editorStore.activeDocumentId,
)

const threadRows = computed(() =>
	(
		[
			{ id: "open", icon: "mingcute:round-line" },
			{ id: "resolved", icon: "mingcute:check-circle-line" },
			{ id: "detached", icon: "mingcute:unlink-line" },
		] as const
	).map(({ id, icon }): FilterRow => {
		const active = filters.value.threadStatus === id

		return {
			id: id,
			label: t(`editor.activity-timeline.filters.thread.options.${id}`),
			icon: icon,
			active: active,
			onClick: () => {
				setFilter({ threadStatus: active ? null : id })
			},
		}
	}),
)
const branchRows = computed(() =>
	(fetchBranches.state.value.data ?? [])
		// a branch that is still being created has a temporary id
		.filter((branch) => isXid(branch.branchId))
		.sort((a, b) => Number(b.default) - Number(a.default))
		.map((branch): FilterRow => {
			const kind = branch.default ? "main" : "draft"
			const active = filters.value.branchId === branch.branchId

			return {
				id: branch.branchId,
				label: t(`general.branch-labels.${kind}-short`),
				icon: branch.default
					? "mingcute:lock-line"
					: "mingcute:git-branch-line",
				active: active,
				onClick: () => {
					setFilter({ branchId: active ? null : branch.branchId })
				},
			}
		}),
)
const originRows = computed(() =>
	(
		[
			{ id: "editor", icon: "mingcute:pencil-line" },
			{ id: "assistant", icon: "mingcute:sparkles-line" },
			{ id: "mcp", icon: "mingcute:plugin-line" },
			{ id: "automatic", icon: "mingcute:lightning-line" },
		] as const
	).map(({ id, icon }): FilterRow => {
		const active = filters.value.origin === id

		return {
			id: id,
			label: t(`editor.activity-timeline.filters.origin.options.${id}`),
			icon: icon,
			active: active,
			onClick: () => {
				setFilter({ origin: active ? null : id })
			},
		}
	}),
)
const groups = computed(() => [
	{
		id: "thread",
		label: t("editor.activity-timeline.filters.thread.label"),
		rows: threadRows.value,
	},
	{
		id: "branch",
		label: t("editor.activity-timeline.filters.branch.label"),
		rows: branchRows.value,
	},
	{
		id: "origin",
		label: t("editor.activity-timeline.filters.origin.label"),
		rows: originRows.value,
	},
])

function setFilter(change: Partial<ActivityTimelineFilters>) {
	filters.value = { ...filters.value, ...change }
}
</script>
<template>
	<div
		:class="
			cn(
				'flex flex-col',
				props.insideSheet
					? 'gap-4'
					: 'gap-6 rounded-lg bg-muted px-2 pt-3.5 pb-2.5',
			)
		"
	>
		<section v-for="group in groups" :key="group.id">
			<h3
				class="px-2 text-2xs font-semibold tracking-wide text-muted-foreground/70 uppercase"
			>
				{{ group.label }}
			</h3>
			<div class="mt-1.5 flex flex-col gap-0.5">
				<ShadcnUiButton
					v-for="row in group.rows"
					:key="row.id"
					variant="ghost"
					size="2sm"
					:active="row.active"
					:aria-pressed="row.active"
					:class="
						cn(
							'w-full justify-start gap-2 px-2 font-normal has-[>svg]:px-2',
							props.insideSheet ? 'h-9' : 'data-[status=active]:bg-accent',
						)
					"
					@click="row.onClick"
				>
					<Icon
						:name="row.icon"
						class="size-3.5 shrink-0 text-muted-foreground"
					/>
					<span class="min-w-0 flex-1 truncate text-left">{{ row.label }}</span>
					<Icon
						v-if="row.active"
						name="mingcute:check-line"
						class="size-3.5 shrink-0 text-foreground"
					/>
				</ShadcnUiButton>
			</div>
		</section>
	</div>
</template>
