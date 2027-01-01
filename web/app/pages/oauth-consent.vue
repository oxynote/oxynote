<script setup lang="ts">
import McpPermissionsField from "~/components/settings/mcp/McpPermissionsField.vue"
import { showRequestErrorToast, showToastMessage } from "~/components/toast"

// this page is the OAuth consent step (better-auth's consentPage): the
// provider redirects here with a signed authorization query, the
// logged-in user decides, and the decision endpoint answers with the
// redirect that continues the flow. Logged-out users bounce through
// /login and return with the query intact via ?next=. Web-only by
// design — MCP clients open the flow in the system browser.
definePageMeta({
	name: "oauth-consent",
	middleware: (to) => {
		if (!to.query.client_id || typeof to.query.client_id !== "string") {
			return navigateTo("/")
		}
	},
})

const { t } = useI18n({ useScope: "global" })
useHead({
	title: () => t("oauth.consent.page-title"),
})

const route = useRoute()
const { fetchClients, fetchPublicClient, updateClient, decideConsent } =
	useMCPAPI()

const clientId = computed(() => route.query.client_id as string)
const clientName = ref<string | null>(null)
const deciding = ref(false)
const permissions = ref<MCPPermissions | null>(null)
// the address the approval answers with. Once it is set the client is
// approved, so a retry only saves the permissions again.
const approvedRedirect = ref<string | null>(null)
const saveFailed = ref(false)

// the middleware redirects a request carrying no client_id, so the id is
// always there to fall back on when the name cannot be resolved.
const displayName = computed(() => clientName.value ?? clientId.value)

const requestedScopes = computed(() => {
	const scope = route.query.scope

	if (typeof scope !== "string") {
		return []
	}

	return scope.split(" ").filter(Boolean)
})

const staysConnected = computed(() =>
	requestedScopes.value.includes("offline_access"),
)

// a client picks its own name, so the address is the only proof of who
// gets the access. A custom scheme has the origin "null", so the address is
// built from its parts. The server refuses the decision if the query was
// changed.
const redirectAddress = computed(() => {
	const uri = route.query.redirect_uri
	if (typeof uri !== "string" || !URL.canParse(uri)) {
		return null
	}

	const { protocol, host, href } = new URL(uri)

	// an app's own scheme can have no host, as in "com.example.app:/callback".
	return host ? `${protocol}//${host}` : href
})

onMounted(() => Promise.all([loadClientName(), loadPermissions()]))

async function loadClientName() {
	try {
		const client = await fetchPublicClient(clientId.value)
		clientName.value = client.client_name ?? null
	} catch {
		// the consent card falls back to the client id; the decision
		// endpoint is the one that actually validates the request.
	}
}

// without the saved permissions an approval could silently raise a client
// the user has limited, so a failure here blocks it.
async function loadPermissions() {
	const { data, error } = await fetchClients.refresh()
	if (error || !data) {
		showRequestErrorToast(
			error,
			t("oauth.consent.errors.load-failed.title"),
			t("oauth.consent.errors.load-failed.description"),
		)

		return
	}

	permissions.value = requestedMCPPermissions(
		requestedScopes.value,
		data.find((client) => client.id === clientId.value),
	)
}

// returns where the answer sends the user, or null after showing an error.
async function decide(accept: boolean) {
	try {
		const res = await decideConsent(accept, window.location.search)

		const redirect = res.url ?? res.redirect_uri
		if (!redirect) {
			showToastMessage("error", t("oauth.consent.errors.invalid-request"))

			return null
		}

		return redirect
	} catch {
		showToastMessage("error", t("oauth.consent.errors.decision-failed"))

		return null
	}
}

async function deny() {
	deciding.value = true

	const redirect = await decide(false)
	if (redirect) {
		leave(redirect)
		return
	}

	deciding.value = false
}

// the server can store the permissions only once the client is approved.
// The client gets its answer last, so it never connects before they are
// saved.
async function approve() {
	if (!permissions.value) {
		return
	}

	deciding.value = true
	approvedRedirect.value ??= await decide(true)

	if (!approvedRedirect.value) {
		deciding.value = false
		return
	}

	try {
		await updateClient.mutateAsync({
			clientId: clientId.value,
			req: { permissions: permissions.value },
		})
	} catch (err) {
		showRequestErrorToast(
			err,
			t("oauth.consent.errors.save-failed.title"),
			t("oauth.consent.errors.save-failed.description"),
		)
		saveFailed.value = true
		deciding.value = false

		return
	}

	leave(approvedRedirect.value)
}

// a full navigation: the redirect target is the client's own
// redirect_uri (or the provider continuing the flow), not a route of
// this app.
function leave(redirect: string) {
	window.location.href = redirect
}
</script>

<template>
	<main
		class="flex h-dvh min-h-120 min-w-dvw overflow-y-auto bg-background text-foreground"
	>
		<div
			class="m-auto flex w-full max-w-md flex-col gap-5 rounded-md border bg-muted/50 p-6"
		>
			<div class="flex flex-col gap-1.5">
				<i18n-t
					scope="global"
					keypath="oauth.consent.title"
					tag="h1"
					class="text-lg font-semibold"
				>
					<template #client>
						<span>{{ displayName }}</span>
					</template>
				</i18n-t>
				<i18n-t
					scope="global"
					keypath="oauth.consent.description"
					tag="p"
					class="text-2sm leading-4.5 text-muted-foreground"
				>
					<template #client>
						<span class="font-medium">{{ displayName }}</span>
					</template>
				</i18n-t>
			</div>

			<McpPermissionsField
				v-if="permissions"
				v-model="permissions"
				:inert="deciding ? true : undefined"
			/>

			<p
				v-if="staysConnected || redirectAddress"
				class="text-2sm leading-4.5 text-muted-foreground"
			>
				<template v-if="staysConnected">
					{{ `${$t("oauth.consent.stay-connected")} ` }}
				</template>
				<i18n-t
					v-if="redirectAddress"
					scope="global"
					keypath="oauth.consent.redirect"
					tag="span"
				>
					<template #address>
						<span class="font-medium break-all text-foreground">
							{{ redirectAddress }}
						</span>
					</template>
				</i18n-t>
			</p>

			<div class="flex justify-end gap-2">
				<ShadcnUiButton
					v-if="!saveFailed"
					size="sm"
					variant="secondary"
					class="text-2sm"
					:disabled="deciding"
					@click="deny"
				>
					{{ $t("oauth.consent.deny") }}
				</ShadcnUiButton>
				<ShadcnUiButton
					size="sm"
					class="text-2sm"
					:disabled="deciding || !permissions"
					@click="approve"
				>
					{{
						saveFailed ? $t("oauth.consent.retry") : $t("oauth.consent.approve")
					}}
				</ShadcnUiButton>
			</div>
		</div>
	</main>
</template>
