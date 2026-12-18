<script lang="ts" setup>
import { toTypedSchema } from "@vee-validate/zod"
import { useForm } from "vee-validate"
import * as z from "zod"
// for some reason this isn't auto imported
import { FormField as ShadcnUiFormField } from "#layers/ui/app/components/shadcn/ui/form"
import { cn } from "#layers/ui/app/lib/utils"
import { showRequestErrorToast, showToastMessage } from "../../toast"

const EDITED_RESOURCES: AccessResource[] = ["variables", "data-sources", "tags"]

const emit = defineEmits<{
	(event: "back" | "url-change"): void
}>()

const { fetchOrganization, updateOrganization, canRoleManage } =
	useAuthSession()
const { t } = useI18n({ useScope: "global" })
const { uploadOrganizationLogo } = useOrganizationAPI()

const formSchema = toTypedSchema(
	z.object({
		logoUrl: z.string().trim().default(""),
		name: z
			.string()
			.trim()
			.min(2)
			.max(50)
			.regex(/^[a-zA-Z0-9-_' ]+$/, {
				message: t("settings.workspace.errors.name-regex"),
			})
			.refine((name) => createNameSlug(name).length > 0, {
				message: t("settings.workspace.errors.name-empty-slug"),
			})
			.default(""),
	}),
)
const form = useForm({
	validationSchema: formSchema,
})

const logoInput = useTemplateRef<HTMLInputElement>("logoInput")
const loading = ref<"logo" | null>(null)
const organization = computed(() => fetchOrganization.state.value.data?.data)

// the organization arrives asynchronously, so the form follows it rather
// than reading it once during setup. A dialog mounted before the query
// settles would keep showing an empty name, and one reopened after a save
// would show the value from before it. Resetting only while the form is clean
// leaves a half-typed edit alone.
watchImmediate(organization, (org) => {
	if (!org || form.meta.value.dirty) {
		return
	}

	form.resetForm({
		values: {
			logoUrl: org.logo || "",
			name: org.name,
		},
	})
})

const onSubmit = form.handleSubmit(async (values) => {
	const data: { logo?: string; name?: string } = {}
	if (values.logoUrl !== fetchOrganization.state.value.data?.data?.logo) {
		data.logo = values.logoUrl
	}

	if (values.name !== fetchOrganization.state.value.data?.data?.name) {
		data.name = values.name
	}

	if (Object.keys(data).length === 0) {
		return
	}

	const { error } = (await updateOrganization({
		data: data,
		organizationId: fetchOrganization.state.value.data?.data?.id || "",
	})) as AuthResponse
	if (error) {
		loading.value = null

		if (data.logo) {
			showToastMessage(
				"error",
				t("settings.workspace.errors.toasts.logo.title"),
				t("settings.workspace.errors.toasts.logo.description"),
			)
		}

		if (data.name) {
			showToastMessage(
				"error",
				t("settings.workspace.errors.toasts.name.title"),
				t("settings.workspace.errors.toasts.name.description"),
			)
		}

		return
	}

	await fetchOrganization.refetch()

	loading.value = null

	if (data.logo) {
		showToastMessage(
			"success",
			t("settings.workspace.success-messages.logo.title"),
		)
	}

	if (data.name) {
		showToastMessage(
			"success",
			t("settings.workspace.success-messages.name.title"),
		)
	}
})

async function handleLogoChange(event: Event) {
	const input = event.target as HTMLInputElement | null
	const file = input?.files?.[0]

	if (input) {
		input.value = ""
	}

	if (!file) {
		return
	}

	loading.value = "logo"

	try {
		const uploadedUrl = await uploadOrganizationLogo.mutateAsync(file)
		form.setFieldValue("logoUrl", uploadedUrl)
		await onSubmit()
	} catch (error) {
		if (!handleStorageError(error, t)) {
			showRequestErrorToast(
				error,
				t("settings.workspace.errors.toasts.logo.title"),
				t("settings.workspace.errors.toasts.logo.description"),
			)
		}
	} finally {
		loading.value = null
	}
}

function handleAvatarClick() {
	if (!canRoleManage.value || loading.value === "logo") {
		return
	}

	logoInput.value?.click()
}
</script>
<template>
	<SettingsPage
		:title="$t('settings.workspace.general-title')"
		:description="$t('settings.workspace.general-description')"
		@back="emit('back')"
	>
		<form class="flex flex-col" autocomplete="off" @submit.prevent="onSubmit">
			<SettingsCard>
				<ShadcnUiFormField v-slot="{ componentField }" name="logoUrl">
					<ShadcnUiFormItem
						class="flex w-full items-center justify-between gap-2"
					>
						<div class="flex flex-col gap-0.5">
							<ShadcnUiFormLabel disable-destructive-effect class="text-2base">
								{{ $t("settings.workspace.logo-label") }}
							</ShadcnUiFormLabel>
							<div class="text-xs text-muted-foreground">
								{{ $t("settings.workspace.logo-description") }}
							</div>
						</div>
						<ShadcnUiFormControl>
							<ShadcnUiAvatar
								:class="
									cn(
										'group/avatar size-8.5 rounded-md border',
										canRoleManage && 'cursor-pointer',
									)
								"
								@click="handleAvatarClick"
							>
								<ShadcnUiAvatarImage
									:src="componentField.modelValue"
									:alt="$t('settings.workspace.logo-alt')"
								/>
								<ShadcnUiAvatarFallback class="rounded-none">
									<LazyDefaultAvatar
										kind="organization"
										:seed="fetchOrganization.state.value.data?.data?.id || ''"
										:name="fetchOrganization.state.value.data?.data?.name"
									/>
								</ShadcnUiAvatarFallback>
								<div
									v-if="canRoleManage"
									:data-loading="loading === 'logo' ? '' : undefined"
									class="absolute top-1/2 left-1/2 z-10 flex size-full -translate-x-1/2 -translate-y-1/2 items-center justify-center bg-black/40 opacity-0 transition group-hover/avatar:opacity-100 data-loading:opacity-100 dark:bg-white/50"
								>
									<Icon
										:name="
											loading === 'logo'
												? 'svg-spinners:blocks-shuffle-3'
												: 'lucide:pencil'
										"
										class="text-muted"
										size="1rem"
									/>
								</div>
							</ShadcnUiAvatar>
							<input
								ref="logoInput"
								type="file"
								aria-hidden="true"
								accept="image/png,image/jpeg,image/webp"
								class="hidden"
								@change="handleLogoChange"
							/>
						</ShadcnUiFormControl>
					</ShadcnUiFormItem>
				</ShadcnUiFormField>
				<div class="my-3.5 h-px w-full bg-border" />
				<ShadcnUiFormField v-slot="{ componentField }" name="name">
					<ShadcnUiFormItem
						class="flex w-full flex-col justify-between gap-2 sm:flex-row sm:items-center"
					>
						<div class="flex flex-col gap-0.5">
							<ShadcnUiFormLabel disable-destructive-effect class="text-2base">
								{{ $t("settings.workspace.name-label") }}
							</ShadcnUiFormLabel>
							<div class="text-xs text-muted-foreground">
								{{ $t("settings.workspace.name-description") }}
							</div>
						</div>
						<div class="w-full shrink-0 sm:w-44 md:w-52">
							<ShadcnUiFormControl v-if="canRoleManage">
								<ShadcnUiInput
									type="text"
									:placeholder="$t('settings.workspace.name-placeholder')"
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
				<div class="my-3.5 h-px w-full bg-border" />
				<div
					class="flex w-full flex-col justify-between gap-2 sm:flex-row sm:items-center"
				>
					<div class="flex flex-col gap-0.5">
						<div class="text-2base">
							{{ $t("settings.workspace.url-label") }}
						</div>
						<div class="text-xs text-muted-foreground">
							{{ $t("settings.workspace.url-description") }}
						</div>
					</div>
					<div
						class="flex w-full items-center justify-between gap-1.5 sm:max-w-44 sm:min-w-44 sm:justify-end md:max-w-52 md:min-w-0 lg:max-w-70"
					>
						<div class="mb-1 flex min-w-0 items-center">
							<div class="flex-1 text-2sm text-muted-foreground">
								{{ $t("settings.workspace.url-prefix") }}
							</div>
							<div class="truncate text-2sm">
								{{ fetchOrganization.state.value.data?.data?.slug }}
							</div>
						</div>
						<ShadcnUiButton
							v-if="canRoleManage"
							type="button"
							class="size-6 shrink-0 bg-transparent p-0"
							variant="outline"
							@click="emit('url-change')"
						>
							<Icon name="lucide:pencil" size="0.75rem" />
							<span class="sr-only">
								{{
									$t("settings.workspace.url-change-button-screen-reader-hint")
								}}
							</span>
						</ShadcnUiButton>
					</div>
				</div>
			</SettingsCard>
		</form>
		<SettingsGeneralResourceEditors
			v-for="resource in EDITED_RESOURCES"
			:key="resource"
			:resource="resource"
			class="mt-6"
		/>
	</SettingsPage>
</template>
