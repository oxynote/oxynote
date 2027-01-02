<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import { showToastMessage } from "../../toast"
import DataSourceFeedPills from "./DataSourceFeedPills.vue"

type Feed = "metrics" | "logs"

const FILTERS = ["all", "metrics", "logs"] as const
// feeds lists the kinds of block that can query a data source of the type
const TYPES: {
	key: DataSourceType
	feeds: Feed[]
}[] = [
	{
		key: DataSourceType.Prometheus,
		feeds: ["metrics"],
	},
	{
		key: DataSourceType.VictoriaMetrics,
		feeds: ["metrics"],
	},
	{
		key: DataSourceType.Loki,
		feeds: ["logs"],
	},
	{
		key: DataSourceType.VictoriaLogs,
		feeds: ["logs"],
	},
	{
		key: DataSourceType.OpenSearch,
		feeds: ["logs"],
	},
	{
		key: DataSourceType.Elasticsearch,
		feeds: ["logs"],
	},
	{
		key: DataSourceType.PostgreSQL,
		feeds: ["metrics"],
	},
	{
		key: DataSourceType.Supabase,
		feeds: ["metrics"],
	},
	{
		key: DataSourceType.MySQL,
		feeds: ["metrics"],
	},
	{
		key: DataSourceType.MariaDB,
		feeds: ["metrics"],
	},
]

const emit = defineEmits<{
	(e: "back"): void
	(e: "data-source-creation", type: DataSourceType): void
	(e: "data-source-update" | "data-source-removal", ds: DataSource): void
}>()

const { fetchDataSources } = useDataSourceAPI()
const { canManage } = useAccessAPI()
const { t } = useI18n({ useScope: "global" })
const isDesktop = useMediaQuery("(min-width: 768px)")

const canManageDataSources = canManage("data-sources")
const filter = ref<(typeof FILTERS)[number]>("all")
const types = computed(() =>
	TYPES.filter(
		(type) => filter.value === "all" || type.feeds.includes(filter.value),
	),
)
const connected = computed(() =>
	(fetchDataSources.state.value.data ?? []).flatMap((dataSource) => {
		const type = types.value.find((type) => type.key === dataSource.type)
		if (!type || dataSource.status === DataSourceStatus.LocalOptimisticInsert) {
			return []
		}

		return [{ dataSource, type }]
	}),
)

async function copyURL(dataSource: DataSource) {
	await navigator.clipboard.writeText(dataSource.url)
	showToastMessage("success", t("settings.data-sources.url-copied"))
}
</script>
<template>
	<SettingsPage
		:title="$t('settings.data-sources.title')"
		:description="$t('settings.data-sources.description')"
		@back="emit('back')"
	>
		<template #action>
			<ShadcnUiSelect v-model="filter">
				<ShadcnUiSelectTrigger
					disable-default-styles
					as-child
					:aria-label="$t('settings.data-sources.filter-label')"
				>
					<ShadcnUiButton
						variant="ghost-plain"
						size="custom"
						class="h-7 gap-1.5 p-0 text-sm"
					>
						<Icon name="mingcute:filter-2-line" class="size-4 scale-120" />
						{{ $t(`settings.data-sources.filters.${filter}`) }}
						<Icon
							v-if="!isDesktop"
							name="mingcute:down-line"
							class="size-3.5 text-muted-foreground"
						/>
					</ShadcnUiButton>
				</ShadcnUiSelectTrigger>
				<ShadcnUiSelectContent inside-modal align="end">
					<template v-for="(option, index) in FILTERS" :key="option">
						<ShadcnUiSelectSeparator v-if="index === 1" />
						<ShadcnUiSelectItem :value="option" class="py-0.75">
							<span class="text-2sm leading-5 text-popover-foreground">
								{{ $t(`settings.data-sources.filters.${option}`) }}
							</span>
						</ShadcnUiSelectItem>
					</template>
				</ShadcnUiSelectContent>
			</ShadcnUiSelect>
		</template>
		<SettingsSectionLabel :count="connected.length">
			{{ $t("settings.data-sources.connected-title") }}
		</SettingsSectionLabel>
		<SettingsCard>
			<div v-if="connected.length === 0" class="text-2sm text-muted-foreground">
				<template v-if="filter !== 'all'">
					{{ $t("settings.data-sources.none-matching-filter") }}
				</template>
				<template v-else-if="canManageDataSources">
					{{ $t("settings.data-sources.none-connected") }}
				</template>
				<template v-else>
					{{ $t("settings.data-sources.none-connected-non-owner") }}
				</template>
			</div>
			<template
				v-for="({ dataSource, type }, index) in connected"
				:key="dataSource.id"
			>
				<div v-if="index > 0" class="my-3.5 h-px w-full bg-border" />
				<div class="flex items-center justify-between gap-4">
					<div class="flex min-w-0 items-center gap-2">
						<ShadcnUiTooltip>
							<ShadcnUiTooltipTrigger as-child>
								<DataSourceStatusIcon :data-source="dataSource" />
							</ShadcnUiTooltipTrigger>
							<ShadcnUiTooltipContent side="bottom">
								{{
									t(
										`settings.data-sources.${type.key}.status-messages.${dataSource.status}`,
									)
								}}
							</ShadcnUiTooltipContent>
						</ShadcnUiTooltip>
						<div class="flex min-w-0 flex-col">
							<div class="flex items-center gap-1">
								<span class="truncate text-sm">{{ dataSource.name }}</span>
								<DataSourceFeedPills :feeds="type.feeds" />
							</div>
							<div class="truncate text-2sm text-muted-foreground">
								{{
									$t("settings.data-sources.type-and-url", {
										type: $t(`settings.data-sources.${type.key}.title`),
										url: dataSource.url,
									})
								}}
							</div>
						</div>
					</div>
					<div class="flex shrink-0 items-center gap-2 md:gap-4">
						<SettingsDateColumn
							v-if="isDesktop"
							:label="$t(`settings.data-sources.${type.key}.connected-label`)"
							:date="dataSource.createdAt"
						/>
						<ShadcnUiDropdownMenu>
							<ShadcnUiDropdownMenuTrigger as-child>
								<ShadcnUiButton
									type="button"
									variant="ghost"
									size="icon"
									:class="cn('size-5')"
								>
									<Icon name="lucide:ellipsis" />
									<span class="sr-only">
										{{
											$t(
												`settings.data-sources.${type.key}.option-button-screen-reader-hint`,
											)
										}}
									</span>
								</ShadcnUiButton>
							</ShadcnUiDropdownMenuTrigger>
							<ShadcnUiDropdownMenuContent
								side="bottom"
								align="end"
								loop
								inside-modal
							>
								<ShadcnUiDropdownMenuItem @click="copyURL(dataSource)">
									<Icon name="lucide:copy" />
									<span>
										{{ $t("settings.data-sources.copy-url") }}
									</span>
								</ShadcnUiDropdownMenuItem>
								<ShadcnUiDropdownMenuItem
									v-if="canManageDataSources"
									@click="emit('data-source-update', dataSource)"
								>
									<Icon name="lucide:settings" />
									<span>
										{{
											$t(
												`settings.data-sources.${type.key}.options.update.title`,
											)
										}}
									</span>
								</ShadcnUiDropdownMenuItem>
								<ShadcnUiDropdownMenuItem
									v-if="canManageDataSources"
									variant="destructive"
									@click="emit('data-source-removal', dataSource)"
								>
									<Icon name="lucide:trash-2" />
									<span>
										{{
											$t(
												`settings.data-sources.${type.key}.options.delete.title`,
											)
										}}
									</span>
								</ShadcnUiDropdownMenuItem>
							</ShadcnUiDropdownMenuContent>
						</ShadcnUiDropdownMenu>
					</div>
				</div>
			</template>
		</SettingsCard>
		<template v-if="canManageDataSources">
			<SettingsSectionLabel class="mt-6" :count="types.length">
				{{ $t("settings.data-sources.available-title") }}
			</SettingsSectionLabel>
			<div class="grid grid-cols-1 gap-2 lg:grid-cols-2">
				<button
					v-for="type in types"
					:key="type.key"
					type="button"
					:aria-label="
						$t(
							`settings.action-modals.data-source-upsert.title.creation.${type.key}`,
						)
					"
					class="flex h-15 cursor-pointer items-center gap-3 rounded-md border bg-muted/50 px-3 text-left transition-colors hover:border-ring"
					@click="emit('data-source-creation', type.key)"
				>
					<DataSourceLogo :type="type.key" class="size-8.5 border" />
					<div class="flex min-w-0 flex-1 flex-col">
						<div class="flex items-center gap-1">
							<span class="truncate text-sm">
								{{ $t(`settings.data-sources.${type.key}.title`) }}
							</span>
							<DataSourceFeedPills :feeds="type.feeds" />
						</div>
						<div class="truncate text-2sm text-muted-foreground">
							{{ $t(`settings.data-sources.${type.key}.description`) }}
						</div>
					</div>
					<Icon
						name="mingcute:add-line"
						class="size-4 shrink-0 text-muted-foreground"
					/>
				</button>
			</div>
		</template>
	</SettingsPage>
</template>
