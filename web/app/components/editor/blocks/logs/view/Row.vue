<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import HighlightedText from "./HighlightedText.vue"
import LevelPill from "./LevelPill.vue"
import RowDetails from "./RowDetails.vue"
import UnsearchedPart from "./UnsearchedPart.vue"
import { summarizeLog } from "../rows"
import type { LineFormat, LogDialect, LogFilter } from "../dialect"
import { formatLogTime } from "../timestamp"
import type { LogTimestampFormat } from "../utils"

// the marks between a line's parts and between a key and its value
const PART_SEPARATOR = " · "
const PAIR_SEPARATOR = " "
const KEY_VALUE_SEPARATOR = "="

const props = defineProps<{
	log: Log
	timestampFormat: LogTimestampFormat
	search: string
	dialect: LogDialect
	lineFilterFormats: LineFormat[]
}>()
const emit = defineEmits<{
	(e: "filter", filter: LogFilter): void
}>()
const expanded = defineModel<boolean>("expanded", { required: true })

const { d } = useI18n({ useScope: "global" })

const time = computed(() =>
	formatLogTime(props.log.time, props.timestampFormat, d),
)
const summary = computed(() => summarizeLog(props.log, props.dialect))
<<<<<<< HEAD
const terms = computed(() => props.dialect.searchTerms(props.search))
const searching = computed(() => terms.value.length > 0)
// the search runs on the line only. So only the message and the fields
=======
const searching = computed(() => props.search.trim().length > 0)

// Loki's search runs on the line only, so only the message and the fields
>>>>>>> ec0e4880 (fix(web): search all stored fields in VictoriaLogs)
// taken from the line can match. While a search is on, the other parts
// fade and a tooltip says why. Dialects with indexesAllFields search stored
// fields and labels too (both keys and values).
const groups = computed(() =>
	[
		{
			kind: "fields" as const,
			pairs: summary.value.extracted,
			searched: true,
			searchKeys: true,
		},
		{
			kind: "fields" as const,
			pairs: summary.value.fields,
			searched: props.dialect.indexesAllFields,
			searchKeys: false,
		},
		{
			kind: "labels" as const,
			pairs: summary.value.labels,
			searched: props.dialect.indexesAllFields,
			searchKeys: false,
		},
	].filter((g) => g.pairs.length),
)
</script>
<template>
	<ShadcnUiCollapsible v-model:open="expanded">
		<ShadcnUiCollapsibleTrigger
			:class="
				cn(
					'group flex h-8 w-full cursor-pointer items-center gap-2 px-2.5 text-left hover:bg-muted',
					expanded && 'bg-muted',
				)
			"
		>
			<span
				v-if="time"
				class="shrink-0 text-2sm whitespace-nowrap tabular-nums"
			>
				<span class="text-muted-foreground/70">{{ time.date }}</span>
				<template v-if="time.date">
					{{ PAIR_SEPARATOR }}
				</template>
				<span class="text-muted-foreground">{{ time.time }}</span>
			</span>
			<LevelPill :level="props.log.level" />
			<!-- the summary scrolls sideways on its own, and the text is cut off
			at its edges -->
			<span
				class="min-w-0 flex-1 [scrollbar-width:none] overflow-x-auto overflow-y-hidden overscroll-x-none text-2sm whitespace-nowrap text-foreground"
			>
				<HighlightedText :text="summary.message" :terms="terms" />
				<template v-for="(group, groupIndex) in groups" :key="groupIndex">
					<span
						v-if="summary.message || groupIndex > 0"
						class="text-muted-foreground/70"
					>
						{{ PART_SEPARATOR }}
					</span>
					<component
						:is="searching && !group.searched ? UnsearchedPart : 'span'"
						v-bind="searching && !group.searched ? { kind: group.kind } : {}"
					>
						<template v-for="([key, value], index) in group.pairs" :key="index">
							<template v-if="index > 0">{{ PAIR_SEPARATOR }}</template>
							<span class="text-muted-foreground">
								<HighlightedText
									:text="key"
<<<<<<< HEAD
									:terms="group.searchKeys ? terms : []"
=======
									:search="group.searched ? props.search : ''"
>>>>>>> d815953c (fix(web): use pack_json for VictoriaLogs cross-field search and highlight keys)
								/>
							</span>
							<span class="text-muted-foreground/70">
								{{ KEY_VALUE_SEPARATOR }}
							</span>
							<HighlightedText
								:text="value"
								:terms="group.searched ? terms : []"
							/>
						</template>
					</component>
				</template>
			</span>
			<!-- the chevron takes no room while it is hidden, so the summary uses
			the full width until the row is hovered or open -->
			<Icon
				name="mingcute:right-line"
				:class="
					cn(
						'-ml-2 h-3.5 w-0 shrink-0 text-muted-foreground/70 opacity-0 transition-transform duration-150 group-hover:ml-0 group-hover:w-3.5 group-hover:opacity-100',
						expanded && 'ml-0 w-3.5 rotate-90 opacity-100',
					)
				"
			/>
		</ShadcnUiCollapsibleTrigger>
		<ShadcnUiCollapsibleContent
			class="overflow-hidden data-[state=closed]:animate-collapsible-up data-[state=open]:animate-collapsible-down"
		>
			<RowDetails
				:log="props.log"
				:dialect="props.dialect"
				:line-filter-formats="props.lineFilterFormats"
				:search="props.dialect.indexesAllFields ? props.search : ''"
				@filter="(filter) => emit('filter', filter)"
			/>
		</ShadcnUiCollapsibleContent>
	</ShadcnUiCollapsible>
</template>
