<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import { showToastMessage } from "../../toast"

const NAMES_WAIT_MS = 1000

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

// client display names are looked up per consent. A failed lookup or a
// client without a name is kept as null, so its row shows the fallback.
// Vue does not track Object.hasOwn on a reactive object, so a missing
// name is checked against undefined.
const clientNames = ref<Record<string, string | null>>({})
// the list waits for the consents and every name lookup, so it shows once
// in its final form instead of empty first and then with fallback names.
// A slow lookup holds it back for one second at most. After that a row
// without a name shows the fallback, so every client can still be revoked.
const namesWaitOver = useTimeout(NAMES_WAIT_MS)
const clientsReady = computed(
	() =>
		fetchConsents.status.value !== "pending" &&
		(namesWaitOver.value ||
			consents.value.every(
				(consent) => clientNames.value[consent.clientId] !== undefined,
			)),
)

watch(
	consents,
	async (list) => {
		const missing = list.filter(
			(consent) => clientNames.value[consent.clientId] === undefined,
		)

		await Promise.all(
			missing.map(async ({ clientId }) => {
				try {
					const client = await fetchPublicClient(clientId)
					clientNames.value[clientId] = client.client_name || null
				} catch {
					clientNames.value[clientId] = null
				}
			}),
		)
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

const pendingRevoke = ref<OAuthConsent | null>(null)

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

async function confirmRevoke() {
	if (!pendingRevoke.value) {
		return
	}
	const id = pendingRevoke.value.id
	pendingRevoke.value = null
	await revoke(id)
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
		<template v-if="clientsReady">
			<SettingsSectionLabel class="mt-6">
				{{ $t("settings.mcp.clients-label", { count: consents.length }) }}
			</SettingsSectionLabel>
			<SettingsCard>
				<div
					v-if="consents.length === 0"
					class="text-2sm text-muted-foreground"
				>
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
								@click="pendingRevoke = consent"
							>
								{{ $t("settings.mcp.revoke") }}
							</ShadcnUiButton>
						</div>
					</div>
				</template>
			</SettingsCard>
		</template>
		<ShadcnUiDialog
			:open="pendingRevoke !== null"
			@update:open="(val) => { if (!val) pendingRevoke = null }"
		>
			<ShadcnUiDialogContent
				v-if="pendingRevoke"
				class="max-h-[90dvh] w-[85dvw] overflow-y-auto p-6 text-foreground sm:w-110"
			>
				<ShadcnUiDialogHeader>
					<ShadcnUiDialogTitle>
						{{ $t("settings.mcp.revoke-modal.title") }}
					</ShadcnUiDialogTitle>
					<ShadcnUiDialogDescription>
						{{
							$t("settings.mcp.revoke-modal.description", {
								client: clientLabel(pendingRevoke.clientId),
							})
						}}
					</ShadcnUiDialogDescription>
				</ShadcnUiDialogHeader>
				<ShadcnUiDialogFooter class="mt-4 flex justify-end gap-2">
					<ShadcnUiButton
						type="button"
						variant="outline"
						@click="pendingRevoke = null"
					>
						{{ $t("settings.mcp.revoke-modal.cancel-button") }}
					</ShadcnUiButton>
					<ShadcnUiButton
						type="button"
						variant="destructive"
						data-testid="confirm-revoke-mcp"
						@click="confirmRevoke"
					>
						{{ $t("settings.mcp.revoke-modal.submit-button") }}
					</ShadcnUiButton>
				</ShadcnUiDialogFooter>
			</ShadcnUiDialogContent>
		</ShadcnUiDialog>
	</SettingsPage>
</template>
