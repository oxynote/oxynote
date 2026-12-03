<script lang="ts" setup>
import { showToastMessage } from "../../toast"
import type { OrganizationMember } from "./workspace"

const props = defineProps<{
	member: OrganizationMember
}>()
const emit = defineEmits<{
	(event: "close"): void
}>()

const {
	fetchOrganization,
	cancelOrganizationInvitation,
	removeOrganizationMember,
} = useAuthSession()
const { t } = useI18n({ useScope: "global" })
const loading = ref(false)

// a pending invitation is named by its email, a member by their name
const texts = computed(() => {
	const email = props.member.user.email
	const member = props.member.user.name

	if (props.member.invitationPending) {
		return {
			submit: t(
				"settings.action-modals.workspace-invitation-revocation.submit-button",
			),
			success: t(
				"settings.action-modals.workspace-invitation-revocation.success-message.title",
				{ email },
			),
			errorTitle: t(
				"settings.action-modals.workspace-invitation-revocation.error-message.title",
			),
			errorDescription: t(
				"settings.action-modals.workspace-invitation-revocation.error-message.description",
				{ email },
			),
		}
	}

	return {
		submit: t("settings.action-modals.workspace-member-removal.submit-button"),
		success: t(
			"settings.action-modals.workspace-member-removal.success-message.title",
			{ member },
		),
		errorTitle: t(
			"settings.action-modals.workspace-member-removal.error-message.title",
			{ member },
		),
		errorDescription: t(
			"settings.action-modals.workspace-member-removal.error-message.description",
			{ member },
		),
	}
})

async function removeMember() {
	loading.value = true
	await delay(300) // show loading spinner for at least a moment

	if (props.member.invitationPending) {
		const { error } = (await cancelOrganizationInvitation({
			invitationId: props.member.id,
		})) as AuthResponse
		if (error) {
			loading.value = false
			showToastMessage(
				"error",
				texts.value.errorTitle,
				texts.value.errorDescription,
			)
			emit("close")

			return
		}
	} else {
		const { error } = (await removeOrganizationMember({
			memberIdOrEmail: props.member.id,
		})) as AuthResponse
		if (error) {
			loading.value = false
			showToastMessage(
				"error",
				texts.value.errorTitle,
				texts.value.errorDescription,
			)
			emit("close")

			return
		}
	}

	await fetchOrganization.refetch()

	showToastMessage("success", texts.value.success)
	emit("close")
}
</script>
<template>
	<div class="flex flex-col gap-5">
		<ShadcnUiDialogDescription as-child class="text-2sm">
			<i18n-t
				v-if="props.member.invitationPending"
				scope="global"
				keypath="settings.action-modals.workspace-invitation-revocation.description"
				tag="p"
			>
				<template #email>
					<span class="font-medium text-foreground">
						{{ props.member.user.email }}
					</span>
				</template>
			</i18n-t>
			<i18n-t
				v-else
				scope="global"
				keypath="settings.action-modals.workspace-member-removal.description"
				tag="p"
			>
				<template #member>
					<span class="font-medium text-foreground">
						{{ props.member.user.name }}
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
				@click="removeMember()"
			>
				<Icon
					v-show="loading"
					name="svg-spinners:blocks-shuffle-3"
					class="size-3"
				/>
				{{ texts.submit }}
			</ShadcnUiButton>
			<ShadcnUiButton
				type="button"
				size="sm"
				variant="secondary"
				:disabled="loading"
				class="text-2sm"
				@click="emit('close')"
			>
				{{
					$t("settings.action-modals.workspace-member-removal.cancel-button")
				}}
			</ShadcnUiButton>
		</div>
	</div>
</template>
