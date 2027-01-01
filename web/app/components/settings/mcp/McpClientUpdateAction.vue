<script lang="ts" setup>
import { toTypedSchema } from "@vee-validate/zod"
import { useForm } from "vee-validate"
import * as z from "zod"
// for some reason this isn't auto imported
import { FormField as ShadcnUiFormField } from "#layers/ui/app/components/shadcn/ui/form"
import { cn } from "#layers/ui/app/lib/utils"
import { showRequestErrorToast, showToastMessage } from "../../toast"
import McpPermissionsField from "./McpPermissionsField.vue"

const props = defineProps<{
	client: MCPClient
}>()
const emit = defineEmits<{
	(event: "close"): void
}>()

const { updateClient } = useMCPAPI()
const { t } = useI18n({ useScope: "global" })

const initialName = props.client.name ?? props.client.registeredName ?? ""
// a client can have no name at all, and then it may stay without one
const formSchema = toTypedSchema(
	z.object({
		name: z
			.string()
			.trim()
			.min(initialName ? 1 : 0)
			.max(128)
			.default(initialName),
	}),
)
const form = useForm({
	validationSchema: formSchema,
})
const permissions = ref(props.client.permissions)
const loading = ref(false)

const onSubmit = form.handleSubmit(async (values) => {
	const name = values.name || t("settings.mcp.unknown-client")

	loading.value = true
	await delay(300) // show loading spinner for at least a moment

	try {
		await updateClient.mutateAsync({
			clientId: props.client.id,
			req: {
				...(values.name !== initialName && { name: values.name }),
				permissions: permissions.value,
			},
		})
	} catch (err) {
		loading.value = false
		showRequestErrorToast(
			err,
			t("settings.action-modals.mcp-client-update.error-message.title", {
				name,
			}),
			t("settings.action-modals.mcp-client-update.error-message.description", {
				name,
			}),
		)

		return
	}

	showToastMessage(
		"success",
		t("settings.action-modals.mcp-client-update.success-message.title", {
			name,
		}),
	)
	emit("close")
})
</script>
<template>
	<form
		class="flex w-full flex-col gap-5 pt-1"
		autocomplete="off"
		@submit="onSubmit"
	>
		<ShadcnUiDialogDescription class="sr-only">
			{{ $t("settings.action-modals.mcp-client-update.description") }}
		</ShadcnUiDialogDescription>
		<ShadcnUiFormField v-slot="{ componentField }" name="name">
			<ShadcnUiFormItem class="w-full">
				<ShadcnUiFormLabel disable-destructive-effect class="text-2sm">
					{{ $t("settings.action-modals.mcp-client-update.name-label") }}
				</ShadcnUiFormLabel>
				<ShadcnUiFormControl>
					<ShadcnUiInput
						type="text"
						:placeholder="
							$t('settings.action-modals.mcp-client-update.name-placeholder')
						"
						disable-focus-effect
						disable-destructive-effect
						:class="cn('h-8 text-2sm!', loading && 'pointer-events-none')"
						v-bind="{
							...componentField,
						}"
					/>
				</ShadcnUiFormControl>
				<div
					v-if="props.client.registeredName"
					class="text-xs break-words text-muted-foreground"
				>
					{{
						$t("settings.action-modals.mcp-client-update.registered-as", {
							name: props.client.registeredName,
						})
					}}
				</div>
				<ShadcnUiFormMessage class="text-2xs" />
			</ShadcnUiFormItem>
		</ShadcnUiFormField>
		<McpPermissionsField
			v-model="permissions"
			:inert="loading ? true : undefined"
		/>
		<div class="flex w-full gap-2">
			<ShadcnUiButton
				type="submit"
				size="sm"
				:disabled="loading"
				class="text-2sm"
			>
				<Icon
					v-show="loading"
					name="svg-spinners:blocks-shuffle-3"
					class="size-3"
				/>
				{{ $t("settings.action-modals.mcp-client-update.submit-button") }}
			</ShadcnUiButton>
			<ShadcnUiButton
				type="button"
				size="sm"
				variant="secondary"
				:disabled="loading"
				class="text-2sm"
				@click="emit('close')"
			>
				{{ $t("settings.action-modals.mcp-client-update.cancel-button") }}
			</ShadcnUiButton>
		</div>
	</form>
</template>
