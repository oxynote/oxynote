<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"

const PRESETS: MCPPreset[] = ["read", "write"]
const ACCESS_ORDER: MCPAccess[] = ["write", "read", "off"]

const permissions = defineModel<MCPPermissions>({ required: true })

const { fetchTools } = useMCPAPI()
const { t } = useI18n({ useScope: "global" })

const id = useId()
const categoriesOpen = ref(false)
const level = computed(() => mcpLevel(permissions.value))
const levelOptions = computed(() =>
	PRESETS.map((preset) => ({
		value: preset,
		label: t(`settings.mcp.permissions.levels.${preset}.title`),
		description: t(`settings.mcp.permissions.levels.${preset}.description`),
	})),
)
const summary = computed(() =>
	ACCESS_ORDER.flatMap((access) => {
		const count = MCP_CATEGORIES.filter(
			(category) => permissions.value[category] === access,
		).length

		return count
			? [t(`settings.mcp.permissions.summary.${access}`, { count })]
			: []
	}).join(", "),
)
const categories = computed(() =>
	MCP_CATEGORIES.map((name) => {
		const access = permissions.value[name]
		const tools = (fetchTools.data.value ?? []).filter(
			(tool) => tool.category === name,
		)
		const groups = [
			{
				name: "read",
				allowed: access !== "off",
				tools: tools.filter((tool) => !tool.write),
			},
			{
				name: "write",
				allowed: access === "write",
				tools: tools.filter((tool) => tool.write),
			},
		].filter((group) => group.tools.length)

		return {
			name,
			access,
			toolCount: toolCount(
				groups.filter((g) => g.allowed).flatMap((g) => g.tools).length,
				tools.length,
			),
			groups,
		}
	}),
)

function accessOptions(category: MCPCategory) {
	const choices: MCPAccess[] =
		category === "dataSources" ? ["read", "off"] : ["read", "write"]

	return choices.map((access) => {
		const blocked =
			access === "write" &&
			category !== "documents" &&
			permissions.value.documents === "read"

		return {
			value: access,
			label: t(`settings.mcp.permissions.access.${access}`),
			description: blocked
				? t("settings.mcp.permissions.needs-document-write")
				: undefined,
			disabled: blocked,
		}
	})
}

// empty until the tools have loaded
function toolCount(count: number, total: number) {
	if (total === 0) {
		return ""
	}

	if (count === 0) {
		return t("settings.mcp.permissions.tool-count.none")
	}

	return count === total
		? t("settings.mcp.permissions.tool-count.all", { total })
		: t("settings.mcp.permissions.tool-count.some", { count, total })
}

// "list_documents" reads as "List documents"
function toolLabel(tool: MCPTool) {
	const words = tool.name.replaceAll("_", " ")

	return words.charAt(0).toUpperCase() + words.slice(1)
}
</script>
<template>
	<div class="flex w-full flex-col gap-5">
		<div class="flex items-center justify-between gap-2.5">
			<div class="flex min-w-0 flex-col gap-0.5">
				<span :id="`${id}-label`" class="text-2sm font-medium">
					{{ $t("settings.mcp.permissions.label") }}
				</span>
				<span class="text-xs text-muted-foreground">
					{{ $t(`settings.mcp.permissions.levels.${level}.description`) }}
				</span>
			</div>
			<SettingsInlineSelect
				:label="$t(`settings.mcp.permissions.levels.${level}.title`)"
				:model-value="level"
				:options="levelOptions"
				:labelledby="`${id}-label`"
				align="end"
				@update:model-value="(preset) => (permissions = MCP_PRESETS[preset])"
			/>
		</div>
		<ShadcnUiCollapsible v-model:open="categoriesOpen" class="w-full border-y">
			<ShadcnUiCollapsibleTrigger
				class="flex h-10 w-full cursor-pointer items-center justify-between gap-2 text-2sm leading-none font-medium"
			>
				{{ $t("settings.mcp.permissions.tool-access-label") }}
				<span
					class="flex min-w-0 items-center gap-1.5 text-xs font-normal text-muted-foreground"
				>
					<span v-if="level === 'custom'" class="truncate">
						{{ summary }}
					</span>
					<Icon
						name="lucide:chevron-down"
						:class="
							cn(
								'size-4 shrink-0 transition-[rotate] duration-200 ease-out',
								categoriesOpen && 'rotate-180',
							)
						"
					/>
				</span>
			</ShadcnUiCollapsibleTrigger>
			<ShadcnUiCollapsibleContent
				class="overflow-hidden data-[state=closed]:animate-collapsible-up data-[state=open]:animate-collapsible-down"
			>
				<ShadcnUiCollapsible
					v-for="category in categories"
					:key="category.name"
					v-slot="{ open }"
					class="not-first:border-t"
				>
					<div class="flex min-h-13.5 items-center justify-between gap-2.5">
						<ShadcnUiCollapsibleTrigger
							class="flex min-w-0 flex-1 cursor-pointer items-center gap-2 self-stretch text-left"
						>
							<Icon
								name="mingcute:right-line"
								:class="
									cn(
										'size-3.5 shrink-0 text-muted-foreground transition-[rotate] duration-200 ease-out',
										open && 'rotate-90',
									)
								"
							/>
							<span class="flex min-w-0 flex-col">
								<span :id="`${id}-${category.name}-label`" class="text-sm">
									{{
										$t(`settings.mcp.permissions.categories.${category.name}`)
									}}
								</span>
								<span class="text-xs text-muted-foreground">
									{{ category.toolCount }}
								</span>
							</span>
						</ShadcnUiCollapsibleTrigger>
						<SettingsInlineSelect
							:label="$t(`settings.mcp.permissions.access.${category.access}`)"
							:model-value="category.access"
							:options="accessOptions(category.name)"
							:labelledby="`${id}-${category.name}-label`"
							align="end"
							@update:model-value="
								(access) =>
									(permissions = withMCPAccess(
										permissions,
										category.name,
										access,
									))
							"
						/>
					</div>
					<ShadcnUiCollapsibleContent
						class="overflow-hidden data-[state=closed]:animate-collapsible-up data-[state=open]:animate-collapsible-down"
					>
						<div class="grid grid-cols-2 gap-4 bg-muted/50 py-3 pr-3 pl-5.5">
							<div
								v-for="group in category.groups"
								:key="group.name"
								class="flex min-w-0 flex-col gap-1"
							>
								<div
									class="flex items-center gap-1 text-xs font-medium text-muted-foreground"
								>
									{{
										$t(
											`settings.mcp.permissions.tools.${group.name}${group.allowed ? "" : "-not-allowed"}`,
										)
									}}
									<Icon
										v-if="group.allowed"
										name="mingcute:check-line"
										class="size-3"
									/>
								</div>
								<ul
									:class="
										cn(
											'flex flex-col gap-1 text-2sm',
											!group.allowed && 'text-muted-foreground',
										)
									"
								>
									<li v-for="tool in group.tools" :key="tool.name">
										{{ toolLabel(tool) }}
									</li>
								</ul>
							</div>
						</div>
					</ShadcnUiCollapsibleContent>
				</ShadcnUiCollapsible>
			</ShadcnUiCollapsibleContent>
		</ShadcnUiCollapsible>
	</div>
</template>
