<script lang="ts" setup>
import { showRequestErrorToast, showToastMessage } from "../../toast"

const props = defineProps<{
	team: AccessGroup
}>()
const emit = defineEmits<{
	(event: "close"): void
}>()

const { deleteAccessGroup } = useAccessGroupAPI()
const { t } = useI18n({ useScope: "global" })
const loading = ref(false)

async function deleteTeam() {
	loading.value = true
	await delay(300) // show loading spinner for at least a moment

	try {
		await deleteAccessGroup.mutateAsync(props.team.id)
	} catch (err) {
		loading.value = false
		showRequestErrorToast(
			err,
			t("settings.action-modals.team-deletion.error-message.title", {
				name: props.team.name,
			}),
			errorDescription(err),
		)

		return
	}

	showToastMessage(
		"success",
		t("settings.action-modals.team-deletion.success-message.title", {
			name: props.team.name,
		}),
	)
	emit("close")
}

// a document keeps at least one admin and one maintainer, so the server refuses
// to delete a team that is the last of either
function errorDescription(err: unknown) {
	const code = (err as { data?: { code?: unknown } | null } | null)?.data?.code
	const params = { name: props.team.name }

	switch (code) {
		case ACCESS_GROUP_LAST_ADMIN_CODE:
			return t(
				"settings.action-modals.team-deletion.last-admin-error-message.description",
				params,
			)
		case ACCESS_GROUP_LAST_MAINTAINER_CODE:
			return t(
				"settings.action-modals.team-deletion.last-maintainer-error-message.description",
				params,
			)
		default:
			return t(
				"settings.action-modals.team-deletion.error-message.description",
				params,
			)
	}
}
</script>
<template>
	<div class="flex flex-col gap-5">
		<ShadcnUiDialogDescription as-child class="text-2sm">
			<i18n-t
				scope="global"
				keypath="settings.action-modals.team-deletion.description"
				tag="p"
			>
				<template #name>
					<span class="font-medium text-foreground">
						{{ props.team.name }}
					</span>
				</template>
			</i18n-t>
		</ShadcnUiDialogDescription>
		<div class="flex w-full gap-2">
			<ShadcnUiButton
				type="submit"
				size="sm"
				:disabled="loading"
				class="text-2sm"
				@click="deleteTeam()"
			>
				<Icon
					v-show="loading"
					name="svg-spinners:blocks-shuffle-3"
					class="size-3"
				/>
				{{ $t("settings.action-modals.team-deletion.submit-button") }}
			</ShadcnUiButton>
			<ShadcnUiButton
				type="button"
				size="sm"
				variant="secondary"
				:disabled="loading"
				class="text-2sm"
				@click="emit('close')"
			>
				{{ $t("settings.action-modals.team-deletion.cancel-button") }}
			</ShadcnUiButton>
		</div>
	</div>
</template>
