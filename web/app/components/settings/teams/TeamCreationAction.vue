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

const emit = defineEmits<{
	(event: "close"): void
}>()

const { t } = useI18n({ useScope: "global" })
const { createAccessGroup, updateAccessGroupMembers } = useAccessGroupAPI()
const { people } = useListedSubjects()
const formSchema = toTypedSchema(
	z.object({
		name: z.string().trim().min(1).max(64).default(""),
	}),
)
const form = useForm({
	validationSchema: formSchema,
})

const peopleLabelId = useId()
const selectedIds = ref<string[]>([])
const loading = ref(false)

const selected = computed(() =>
	selectedIds.value.flatMap((id) => {
		const person = people.value.find((p) => p.id === id)

		return person ? [person] : []
	}),
)
const candidates = computed(() =>
	people.value.filter((p) => !selectedIds.value.includes(p.id)),
)

const onSubmit = form.handleSubmit(async (values) => {
	loading.value = true
	await delay(300) // show loading spinner for at least a moment

	let team: AccessGroup

	try {
		team = await createAccessGroup.mutateAsync({ name: values.name })
	} catch (err) {
		loading.value = false

		if (isTeamNameTaken(err)) {
			form.setFieldError(
				"name",
				t("settings.teams.errors.name-taken", { name: values.name }),
			)
			return
		}

		showRequestErrorToast(
			err,
			t("settings.action-modals.team-creation.error-message.title"),
			t("settings.action-modals.team-creation.error-message.description"),
		)

		return
	}

	showToastMessage(
		"success",
		t("settings.action-modals.team-creation.success-message.title", {
			name: team.name,
		}),
	)

	// the team exists by now, so the dialog closes even if its people fail
	if (selectedIds.value.length) {
		try {
			await updateAccessGroupMembers.mutateAsync({
				id: team.id,
				req: { userIds: selectedIds.value },
			})
		} catch (err) {
			showRequestErrorToast(
				err,
				t("settings.action-modals.team-creation.people-error-message.title"),
				t(
					"settings.action-modals.team-creation.people-error-message.description",
					{ name: team.name },
				),
			)
		}
	}

	emit("close")
})

function addPerson(person: ListedSubject) {
	selectedIds.value = [...selectedIds.value, person.id]
}

function removePerson(person: ListedSubject) {
	selectedIds.value = selectedIds.value.filter((id) => id !== person.id)
}
</script>
<template>
	<div class="flex flex-col">
		<ShadcnUiDialogDescription class="text-2sm">
			{{ $t("settings.action-modals.team-creation.description") }}
		</ShadcnUiDialogDescription>
		<form
			class="mt-5 flex w-full flex-col items-center gap-5"
			autocomplete="off"
			@submit="onSubmit"
		>
			<ShadcnUiFormField v-slot="{ componentField }" name="name" class="w-full">
				<ShadcnUiFormItem class="w-full">
					<ShadcnUiFormLabel disable-destructive-effect class="text-2sm">
						{{ $t("settings.action-modals.team-creation.name-label") }}
					</ShadcnUiFormLabel>
					<ShadcnUiFormControl>
						<ShadcnUiInput
							type="text"
							:placeholder="
								$t('settings.action-modals.team-creation.name-placeholder')
							"
							disable-focus-effect
							disable-destructive-effect
							:class="cn('h-8 text-2sm!', loading && 'pointer-events-none')"
							v-bind="{
								...componentField,
							}"
						/>
					</ShadcnUiFormControl>
					<ShadcnUiFormMessage class="text-2xs" />
				</ShadcnUiFormItem>
			</ShadcnUiFormField>
			<div class="flex w-full flex-col gap-2">
				<span :id="peopleLabelId" class="text-2sm leading-none font-medium">
					{{ $t("settings.action-modals.team-creation.people-label") }}
				</span>
				<AccessSubjectPicker
					:subjects="candidates"
					:placeholder="
						$t('settings.action-modals.team-creation.add-people-placeholder')
					"
					fill
					:disabled="loading"
					:labelledby="peopleLabelId"
					@select="addPerson"
				/>
				<SettingsSubjectList
					v-if="selected.length"
					:subjects="selected"
					empty-text=""
					:remove-hint="
						(personName: string) =>
							$t(
								'settings.action-modals.team-creation.remove-person-screen-reader-hint',
								{ name: personName },
							)
					"
					@remove="removePerson"
				/>
			</div>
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
					{{ $t("settings.action-modals.team-creation.submit-button") }}
				</ShadcnUiButton>
				<ShadcnUiButton
					type="button"
					size="sm"
					variant="secondary"
					:disabled="loading"
					class="text-2sm"
					@click="emit('close')"
				>
					{{ $t("settings.action-modals.team-creation.cancel-button") }}
				</ShadcnUiButton>
			</div>
		</form>
	</div>
</template>
