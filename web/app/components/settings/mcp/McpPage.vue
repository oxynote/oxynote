<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import { showToastMessage } from "../../toast"

const emit = defineEmits<{
	(e: "back"): void
}>()

const { fetchConsents, fetchPublicClient, revokeConsent } = useMCPAPI()
const { t } = useI18n({ useScope: "global" })
const config = useRuntimeConfig()
const isDesktop = useMediaQuery("(min-width: 768px)")

const endpointURL = computed(
	() => `${config.public.coreAPIBaseHttpURL}/api/mcp`,
)

const consents = computed(() => fetchConsents.data.value ?? [])

// client display names resolved lazily per consent; a failed lookup
// leaves the id-based fallback in place.
const clientNames = ref<Record<string, string>>({})

watch(
	consents,
	async (list) => {
		for (const consent of list) {
			if (clientNames.value[consent.clientId] !== undefined) {
				continue
			}

			try {
				const client = await fetchPublicClient(consent.clientId)

				if (client.client_name) {
					clientNames.value[consent.clientId] = client.client_name
				}
			} catch {
				// keep the fallback label; the list stays usable.
			}
		}
	},
	{ immediate: true },
)

function clientLabel(clientId: string) {
	return clientNames.value[clientId] ?? t("settings.mcp.unknown-client")
}

function scopeLabel(scope: string) {
	switch (scope) {
		case "documents:read":
			return t("settings.mcp.scopes.documents-read")
		case "documents:write":
			return t("settings.mcp.scopes.documents-write")
		case "data-sources:read":
			return t("settings.mcp.scopes.data-sources-read")
		case "offline_access":
			return t("settings.mcp.scopes.offline-access")
	}

	// a scope this build has no name for is shown verbatim rather than
	// dropped: the client was granted it either way.
	return scope
}

async function revoke(id: string) {
	try {
		await revokeConsent.mutateAsync(id)
	} catch {
		showToastMessage(
			"error",
			t("settings.mcp.errors.revoke.title"),
			t("settings.mcp.errors.revoke.description"),
		)
	}
}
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
		<SettingsSectionLabel class="mt-6">
			{{ $t("settings.mcp.clients-label", { count: consents.length }) }}
		</SettingsSectionLabel>
		<SettingsCard>
			<div v-if="consents.length === 0" class="text-2sm text-muted-foreground">
				{{ $t("settings.mcp.no-clients") }}
			</div>
			<template v-for="(consent, index) in consents" :key="consent.id">
				<div v-if="index > 0" class="my-3.5 h-px w-full bg-border" />
				<div class="flex items-center justify-between gap-4">
					<div class="flex min-w-0 flex-col">
						<div class="truncate text-sm">
							{{ clientLabel(consent.clientId) }}
						</div>
						<div class="truncate text-2sm text-muted-foreground">
							{{ consent.scopes.map(scopeLabel).join(", ") }}
						</div>
					</div>
					<div class="flex shrink-0 items-center gap-2 md:gap-4">
						<SettingsDateColumn
							v-if="isDesktop"
							:label="$t('settings.mcp.authorized-label')"
							:date="consent.createdAt"
						/>
						<ShadcnUiButton
							type="button"
							variant="ghost-plain-destructive"
							:class="cn('p-0 text-sm')"
							@click="revoke(consent.id)"
						>
							{{ $t("settings.mcp.revoke") }}
						</ShadcnUiButton>
					</div>
				</div>
			</template>
		</SettingsCard>
	</SettingsPage>
</template>
