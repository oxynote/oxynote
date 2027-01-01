<script lang="ts" setup>
import { showRequestErrorToast, showToastMessage } from "../../toast"

const props = defineProps<{
	client: MCPClient
}>()
const emit = defineEmits<{
	(event: "close"): void
}>()

const { removeClient } = useMCPAPI()
const { t } = useI18n({ useScope: "global" })

const loading = ref(false)
const name = computed(
	() =>
		props.client.name ??
		props.client.registeredName ??
		t("settings.mcp.unknown-client"),
)

async function remove() {
	loading.value = true
	await delay(300) // show loading spinner for at least a moment

	try {
		await removeClient.mutateAsync(props.client.consentId)
	} catch (err) {
		loading.value = false
		showRequestErrorToast(
			err,
			t("settings.action-modals.mcp-client-removal.error-message.title", {
				name: name.value,
			}),
			t("settings.action-modals.mcp-client-removal.error-message.description", {
				name: name.value,
			}),
		)

		return
	}

	showToastMessage(
		"success",
		t("settings.action-modals.mcp-client-removal.success-message.title", {
			name: name.value,
		}),
	)
	emit("close")
}
</script>
<template>
	<div class="flex flex-col gap-5">
		<ShadcnUiDialogDescription as-child class="text-2sm">
			<i18n-t
				scope="global"
				keypath="settings.action-modals.mcp-client-removal.description"
				tag="p"
			>
				<template #name>
					<span class="font-medium text-foreground">{{ name }}</span>
				</template>
			</i18n-t>
		</ShadcnUiDialogDescription>
		<div class="flex w-full gap-2">
			<ShadcnUiButton
				type="submit"
				size="sm"
				:disabled="loading"
				class="text-2sm"
				@click="remove()"
			>
				<Icon
					v-show="loading"
					name="svg-spinners:blocks-shuffle-3"
					class="size-3"
				/>
				{{ $t("settings.action-modals.mcp-client-removal.submit-button") }}
			</ShadcnUiButton>
			<ShadcnUiButton
				type="button"
				size="sm"
				variant="secondary"
				:disabled="loading"
				class="text-2sm"
				@click="emit('close')"
			>
				{{ $t("settings.action-modals.mcp-client-removal.cancel-button") }}
			</ShadcnUiButton>
		</div>
	</div>
</template>
