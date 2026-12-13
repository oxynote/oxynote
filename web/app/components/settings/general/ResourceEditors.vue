<script lang="ts" setup>
import { showRequestErrorToast, showToastMessage } from "../../toast"
import {
	type ListedSubject,
	useListedSubjects,
} from "~/components/access/subject"

const props = defineProps<{
	resource: AccessResource
}>()

const { t } = useI18n({ useScope: "global" })
const { canRoleManage, fetchAuthSession, fetchOrganization } = useAuthSession()
const { fetchResourceManagers, updateResourceManagers } = useAccessAPI()
const { people, teams, resolve } = useListedSubjects()

const managers = computed(
	() =>
		fetchResourceManagers.data.value?.find((r) => r.resource === props.resource)
			?.managers ?? [],
)
const editors = computed(() => resolve(managers.value))
// owners can always edit, so they are never offered
const candidates = computed(() => {
	const owners = new Set(
		fetchOrganization.state.value.data?.data?.members
			.filter((m) => m.role === "owner")
			.map((m) => m.userId),
	)

	return [...teams.value, ...people.value].filter(
		(s) => !isEditor(s) && !(s.type === "user" && owners.has(s.id)),
	)
})

function isEditor(subject: ListedSubject) {
	return managers.value.some(
		(m) => m.type === subject.type && m.id === subject.id,
	)
}

function isSelf(subject: ListedSubject) {
	return (
		subject.type === "user" &&
		subject.id === fetchAuthSession.state.value.data?.data?.user.id
	)
}

async function addEditor(subject: ListedSubject) {
	await changeEditors(
		[...managers.value, { type: subject.type, id: subject.id }],
		isSelf(subject)
			? t(`settings.workspace.editors.${props.resource}.self-added`)
			: t(`settings.workspace.editors.${props.resource}.added`, {
					name: subject.name,
				}),
	)
}

async function removeEditor(subject: ListedSubject) {
	await changeEditors(
		managers.value.filter(
			(m) => m.type !== subject.type || m.id !== subject.id,
		),
		isSelf(subject)
			? t(`settings.workspace.editors.${props.resource}.self-removed`)
			: t(`settings.workspace.editors.${props.resource}.removed`, {
					name: subject.name,
				}),
	)
}

async function changeEditors(next: AccessSubject[], message: string) {
	try {
		await updateResourceManagers.mutateAsync({
			resource: props.resource,
			req: { managers: next },
		})
	} catch (err) {
		showRequestErrorToast(
			err,
			t("settings.workspace.editors.errors.toasts.update.title"),
			t("settings.workspace.editors.errors.toasts.update.description"),
		)

		return
	}

	showToastMessage("success", message)
}
</script>
<template>
	<div>
		<SettingsSectionLabel :count="editors.length">
			{{ $t(`settings.workspace.editors.${props.resource}.title`) }}
			<template v-if="canRoleManage" #action>
				<AccessSubjectPicker
					:subjects="candidates"
					:placeholder="$t('settings.workspace.editors.search-placeholder')"
					@select="addEditor"
				>
					<ShadcnUiButton
						type="button"
						variant="ghost-plain"
						size="custom"
						class="h-7 gap-1.5 p-0 text-sm"
					>
						<Icon name="lucide:user-round-plus" class="size-4" />
						{{ $t("settings.workspace.editors.add-button") }}
					</ShadcnUiButton>
				</AccessSubjectPicker>
			</template>
		</SettingsSectionLabel>
		<SettingsSubjectList
			:subjects="editors"
			:empty-text="$t(`settings.workspace.editors.${props.resource}.empty`)"
			:remove-hint="
				canRoleManage
					? (name: string) =>
							$t('settings.workspace.editors.remove-screen-reader-hint', {
								name,
							})
					: undefined
			"
			@remove="removeEditor"
		/>
	</div>
</template>
