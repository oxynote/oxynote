<script lang="ts" setup>
import { showToastMessage } from "../../toast"
import type { McpRevocationTarget } from "~/utils/api/mcp"

const props = defineProps<{
	target: McpRevocationTarget
}>()
const emit = defineEmits<{
	(event: "close"): void
}>()

const { revokeConsent } = useMCPAPI()
const { t } = useI18n({ useScope: "global" })
const loading = ref(false)

async function revoke() {
	loading.value = true
	await delay(300) // show loading spinner for at least a moment

	try {
		await revokeConsent.mutateAsync(props.target.id)
	} catch {
		loading.value = false
		showToastMessage(
			"error",
			t("settings.action-modals.mcp-revocation.error-message.title"),
			t("settings.action-modals.mcp-revocation.error-message.description"),
		)

		return
	}

	showToastMessage(
		"success",
		t("settings.action-modals.mcp-revocation.success-message.title"),
	)
	emit("close")
}
</script>
<template>
	<div class="flex flex-col gap-5">
		<ShadcnUiDialogDescription as-child class="text-2sm">
			<i18n-t
				scope="global"
				keypath="settings.action-modals.mcp-revocation.description"
				tag="p"
			>
				<template #name>
					<span class="font-medium text-foreground">
						{{ props.target.name }}
					</span>
				</template>
			</i18n-t>
		</ShadcnUiDialogDescription>
		<div class="flex w-full gap-2">
			<ShadcnUiButton
				type="button"
				size="sm"
				:disabled="loading"
				class="text-2sm"
				@click="revoke()"
			>
				<Icon
					v-show="loading"
					name="svg-spinners:blocks-shuffle-3"
					class="size-3"
				/>
				{{ $t("settings.action-modals.mcp-revocation.submit-button") }}
			</ShadcnUiButton>
			<ShadcnUiButton
				type="button"
				size="sm"
				variant="secondary"
				:disabled="loading"
				class="text-2sm"
				@click="emit('close')"
			>
				{{ $t("settings.action-modals.mcp-revocation.cancel-button") }}
			</ShadcnUiButton>
		</div>
	</div>
</template>
