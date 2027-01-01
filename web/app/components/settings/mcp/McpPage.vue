<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"

const emit = defineEmits<{
	(e: "back"): void
	(e: "mcp-client-update" | "mcp-client-removal", client: MCPClient): void
}>()

const { fetchClients } = useMCPAPI()
const { t } = useI18n({ useScope: "global" })
const config = useRuntimeConfig()
const isDesktop = useMediaQuery("(min-width: 768px)")

const endpointURL = computed(
	() => `${config.public.coreAPIBaseHttpURL}/api/mcp`,
)
const clients = computed(() =>
	fetchClients.data.value?.map((client) => ({
		client,
		name:
			client.name ?? client.registeredName ?? t("settings.mcp.unknown-client"),
		level: mcpLevel(client.permissions),
	})),
)
</script>
<template>
	<SettingsPage
		:title="$t('settings.mcp.title')"
		:description="$t('settings.mcp.description')"
		@back="emit('back')"
	>
		<SettingsCard>
			<div class="flex w-full flex-col gap-2">
				<div class="flex flex-col gap-0.5">
					<div class="text-2base">
						{{ $t("settings.mcp.endpoint-label") }}
					</div>
					<div class="text-xs text-muted-foreground">
						{{ $t("settings.mcp.endpoint-description") }}
					</div>
				</div>
				<div
					class="flex h-8 w-full items-center justify-between gap-1.5 rounded-md border bg-background pr-1 pl-3"
				>
					<code class="min-w-0 truncate font-mono text-2sm">
						{{ endpointURL }}
					</code>
					<CopyButton
						:text="endpointURL"
						:label="$t('settings.mcp.copy-button-screen-reader-hint')"
						:copied-label="$t('settings.mcp.copied')"
						class="size-6 shrink-0 p-0"
						icon-class="size-3"
					/>
				</div>
			</div>
		</SettingsCard>
		<template v-if="clients">
			<SettingsSectionLabel class="mt-6" :count="clients.length">
				{{ $t("settings.mcp.clients-label") }}
			</SettingsSectionLabel>
			<SettingsCard>
				<div v-if="clients.length === 0" class="text-2sm text-muted-foreground">
					{{ $t("settings.mcp.no-clients") }}
				</div>
				<template
					v-for="({ client, name, level }, index) in clients"
					:key="client.id"
				>
					<div v-if="index > 0" class="my-3.5 h-px w-full bg-border" />
					<div class="flex items-center justify-between gap-4">
						<div class="flex min-w-0 flex-col">
							<div class="truncate text-sm">{{ name }}</div>
							<div class="truncate text-2sm text-muted-foreground">
								{{ $t(`settings.mcp.permissions.levels.${level}.title`) }}
							</div>
						</div>
						<div class="flex shrink-0 items-center gap-2 md:gap-4">
							<template v-if="isDesktop">
								<SettingsDateColumn
									:label="$t('settings.mcp.last-used-label')"
									:date="client.lastUsedAt"
									:fallback="$t('settings.mcp.never-used')"
								/>
								<SettingsDateColumn
									:label="$t('settings.mcp.authorized-label')"
									:date="client.authorizedAt"
								/>
							</template>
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
												$t("settings.mcp.option-button-screen-reader-hint", {
													name,
												})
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
									<ShadcnUiDropdownMenuItem
										@click="emit('mcp-client-update', client)"
									>
										<Icon name="mingcute:settings-4-line" />
										<span>{{ $t("settings.mcp.options.update") }}</span>
									</ShadcnUiDropdownMenuItem>
									<ShadcnUiDropdownMenuItem
										variant="destructive"
										@click="emit('mcp-client-removal', client)"
									>
										<Icon name="mingcute:delete-2-line" />
										<span>{{ $t("settings.mcp.options.remove") }}</span>
									</ShadcnUiDropdownMenuItem>
								</ShadcnUiDropdownMenuContent>
							</ShadcnUiDropdownMenu>
						</div>
					</div>
				</template>
			</SettingsCard>
		</template>
	</SettingsPage>
</template>
