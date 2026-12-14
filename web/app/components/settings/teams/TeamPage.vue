<script lang="ts" setup>
import { toTypedSchema } from "@vee-validate/zod"
import { useForm } from "vee-validate"
import * as z from "zod"
// for some reason this isn't auto imported
import { FormField as ShadcnUiFormField } from "#layers/ui/app/components/shadcn/ui/form"
import { cn } from "#layers/ui/app/lib/utils"
import { showRequestErrorToast, showToastMessage } from "../../toast"
import {
	type ListedSubject,
	useListedSubjects,
} from "~/components/access/subject"
import { isTeamNameTaken } from "./team"

const props = defineProps<{
	team: AccessGroup
}>()
const emit = defineEmits<{
	(event: "back"): void
	(event: "team-deletion", team: AccessGroup): void
}>()

const { t, d } = useI18n({ useScope: "global" })
const { canRoleManage, fetchAuthSession } = useAuthSession()
const { updateAccessGroup, updateAccessGroupMembers, uploadAccessGroupImage } =
	useAccessGroupAPI()
const { people } = useListedSubjects()
const formSchema = toTypedSchema(
	z.object({
		name: z.string().trim().min(1).max(64).default(""),
	}),
)
const form = useForm({
	validationSchema: formSchema,
})

const pictureInput = useTemplateRef<HTMLInputElement>("pictureInput")
const uploadingPicture = ref(false)
const members = computed(() =>
	people.value.filter((p) => props.team.userIds.includes(p.id)),
)
const candidates = computed(() =>
	people.value.filter((p) => !props.team.userIds.includes(p.id)),
)

// someone else may rename the team, so the form follows the saved name.
// Resetting only while the form is clean leaves a half-typed edit alone.
watchImmediate(
	() => props.team.name,
	(name) => {
		if (form.meta.value.dirty) {
			return
		}

		form.resetForm({
			values: {
				name: name,
			},
		})
	},
)

const onSubmit = form.handleSubmit(async (values) => {
	if (values.name === props.team.name) {
		return
	}

	try {
		await updateAccessGroup.mutateAsync({
			id: props.team.id,
			req: { name: values.name },
		})
	} catch (err) {
		if (isTeamNameTaken(err)) {
			form.setFieldError(
				"name",
				t("settings.teams.errors.name-taken", { name: values.name }),
			)
			return
		}

		showRequestErrorToast(
			err,
			t("settings.teams.errors.toasts.name.title"),
			t("settings.teams.errors.toasts.name.description"),
		)

		return
	}

	showToastMessage("success", t("settings.teams.success-messages.name.title"))
})

async function changePicture(event: Event) {
	const input = event.target as HTMLInputElement | null
	const file = input?.files?.[0]

	if (input) {
		input.value = ""
	}

	if (!file) {
		return
	}

	uploadingPicture.value = true

	try {
		await uploadAccessGroupImage.mutateAsync({ id: props.team.id, file })
	} catch (err) {
		if (!handleStorageError(err, t)) {
			showRequestErrorToast(
				err,
				t("settings.teams.errors.toasts.picture.title"),
				t("settings.teams.errors.toasts.picture.description"),
			)
		}

		return
	} finally {
		uploadingPicture.value = false
	}

	showToastMessage(
		"success",
		t("settings.teams.success-messages.picture.title"),
	)
}

function isSelf(person: ListedSubject) {
	return person.id === fetchAuthSession.state.value.data?.data?.user.id
}

async function addPerson(person: ListedSubject) {
	await changeMembers(
		[...props.team.userIds, person.id],
		isSelf(person)
			? t("settings.teams.success-messages.self-added.title")
			: t("settings.teams.success-messages.added.title", { name: person.name }),
	)
}

async function removePerson(person: ListedSubject) {
	await changeMembers(
		props.team.userIds.filter((id) => id !== person.id),
		isSelf(person)
			? t("settings.teams.success-messages.self-removed.title")
			: t("settings.teams.success-messages.removed.title", {
					name: person.name,
				}),
	)
}

async function changeMembers(userIds: string[], message: string) {
	try {
		await updateAccessGroupMembers.mutateAsync({
			id: props.team.id,
			req: { userIds },
		})
	} catch (err) {
		showRequestErrorToast(
			err,
			t("settings.teams.errors.toasts.people.title"),
			peopleErrorDescription(err),
		)

		return
	}

	showToastMessage("success", message)
}

// a document keeps at least one admin and one maintainer, so the server refuses
// a change that takes the last of either away
function peopleErrorDescription(err: unknown) {
	switch ((err as { data?: { code?: unknown } | null }).data?.code) {
		case ACCESS_GROUP_LAST_ADMIN_CODE:
			return t("settings.teams.errors.toasts.people.last-admin")
		case ACCESS_GROUP_LAST_MAINTAINER_CODE:
			return t("settings.teams.errors.toasts.people.last-maintainer")
		default:
			return t("settings.teams.errors.toasts.people.description")
	}
}
</script>
<template>
	<SettingsPage
		:title="props.team.name"
		:description="
			$t('settings.teams.created-on', {
				date: d(new Date(props.team.createdAt), 'short'),
			})
		"
		:back-label="$t('settings.teams.back-button')"
		@back="emit('back')"
	>
		<form class="flex flex-col" autocomplete="off" @submit.prevent="onSubmit">
			<SettingsCard>
				<div class="flex w-full items-center justify-between gap-2">
					<div class="flex flex-col gap-0.5">
						<div class="text-2base">
							{{ $t("settings.teams.picture-label") }}
						</div>
						<div class="text-xs text-muted-foreground">
							{{ $t("settings.teams.picture-description") }}
						</div>
					</div>
					<button
						v-if="canRoleManage"
						type="button"
						:disabled="uploadingPicture"
						class="group/avatar relative cursor-pointer rounded-lg"
						@click="pictureInput?.click()"
					>
						<AccessSubjectAvatar
							:subject="{
								type: 'group',
								id: props.team.id,
								name: props.team.name,
								image: props.team.image,
							}"
							class="size-8.5"
						/>
						<span
							:data-loading="uploadingPicture ? '' : undefined"
							class="absolute inset-0 flex items-center justify-center rounded-lg bg-black/40 opacity-0 transition group-hover/avatar:opacity-100 data-loading:opacity-100 dark:bg-white/50"
						>
							<Icon
								:name="
									uploadingPicture
										? 'svg-spinners:blocks-shuffle-3'
										: 'lucide:pencil'
								"
								class="text-muted"
								size="1rem"
							/>
						</span>
						<span class="sr-only">
							{{ $t("settings.teams.picture-change-screen-reader-hint") }}
						</span>
					</button>
					<AccessSubjectAvatar
						v-else
						:subject="{
							type: 'group',
							id: props.team.id,
							name: props.team.name,
							image: props.team.image,
						}"
						class="size-8.5"
					/>
					<input
						ref="pictureInput"
						type="file"
						aria-hidden="true"
						accept="image/png,image/jpeg,image/webp"
						class="hidden"
						@change="changePicture"
					/>
				</div>
				<div class="my-3.5 h-px w-full bg-border" />
				<ShadcnUiFormField v-slot="{ componentField }" name="name">
					<ShadcnUiFormItem
						class="flex w-full flex-col justify-between gap-2 sm:flex-row sm:items-center"
					>
						<div class="flex flex-col gap-0.5">
							<ShadcnUiFormLabel disable-destructive-effect class="text-2base">
								{{ $t("settings.teams.name-label") }}
							</ShadcnUiFormLabel>
							<div class="text-xs text-muted-foreground">
								{{ $t("settings.teams.name-description") }}
							</div>
						</div>
						<div class="w-full shrink-0 sm:w-44 md:w-52">
							<ShadcnUiFormControl v-if="canRoleManage">
								<ShadcnUiInput
									type="text"
									:placeholder="$t('settings.teams.name-placeholder')"
									disable-focus-effect
									disable-destructive-effect
									:class="cn('h-8 w-full text-2sm!')"
									v-bind="{
										...componentField,
									}"
									@blur="onSubmit()"
								/>
							</ShadcnUiFormControl>
							<div v-else class="truncate text-2sm sm:text-right">
								{{ componentField.modelValue }}
							</div>
							<ShadcnUiFormMessage class="text-2xs" />
						</div>
					</ShadcnUiFormItem>
				</ShadcnUiFormField>
			</SettingsCard>
		</form>
		<SettingsSectionLabel class="mt-6" :count="members.length">
			{{ $t("settings.teams.people-label") }}
			<template v-if="canRoleManage" #action>
				<AccessSubjectPicker
					:subjects="candidates"
					:placeholder="$t('settings.teams.search-people-placeholder')"
					@select="addPerson"
				>
					<ShadcnUiButton
						type="button"
						variant="ghost-plain"
						size="custom"
						class="h-7 gap-1.5 p-0 text-sm"
					>
						<Icon name="lucide:user-round-plus" class="size-4" />
						{{ $t("settings.teams.add-people-button") }}
					</ShadcnUiButton>
				</AccessSubjectPicker>
			</template>
		</SettingsSectionLabel>
		<SettingsSubjectList
			:subjects="members"
			:empty-text="$t('settings.teams.no-people')"
			:remove-hint="
				canRoleManage
					? (personName: string) =>
							$t('settings.teams.remove-person-screen-reader-hint', {
								name: personName,
							})
					: undefined
			"
			@remove="removePerson"
		/>
		<template v-if="canRoleManage">
			<SettingsSectionLabel class="mt-6">
				{{ $t("settings.teams.danger-zone-title") }}
			</SettingsSectionLabel>
			<SettingsCard>
				<div
					class="flex w-full flex-col justify-between gap-2 sm:flex-row sm:items-center"
				>
					<div class="flex flex-col gap-0.5">
						<div class="text-2base">
							{{ $t("settings.teams.deletion-label") }}
						</div>
						<div class="text-xs text-muted-foreground">
							{{ $t("settings.teams.deletion-description") }}
						</div>
					</div>
					<div
						class="flex w-full items-center justify-between gap-1.5 sm:max-w-44 sm:min-w-44 sm:justify-end md:max-w-52 md:min-w-0 lg:max-w-70"
					>
						<ShadcnUiButton
							type="button"
							class="gap-1.5 p-0 text-sm"
							variant="ghost-plain-destructive"
							@click="emit('team-deletion', props.team)"
						>
							<Icon name="lucide:trash-2" />
							{{ $t("settings.teams.deletion-button") }}
						</ShadcnUiButton>
					</div>
				</div>
			</SettingsCard>
		</template>
	</SettingsPage>
</template>
