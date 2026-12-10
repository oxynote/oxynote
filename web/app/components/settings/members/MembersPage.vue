<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import type { OrganizationMember } from "./workspace"
import { showToastMessage } from "../../toast"

const emit = defineEmits<{
	(event: "back" | "invitation"): void
	(event: "member-removal", member: OrganizationMember): void
}>()

const {
	fetchOrganization,
	fetchAuthSession,
	updateOrganizationMemberRole,
	canRoleManage,
} = useAuthSession()
const { isEmailEnabled, maxOrganizationMembers } = useAuthAPI()
const { t } = useI18n({ useScope: "global" })
const config = useRuntimeConfig()
const isDesktop = useMediaQuery("(min-width: 768px)")

const members = computed<OrganizationMember[]>(
	() =>
		fetchOrganization.state.value.data?.data?.members.map((m) => {
			return {
				id: m.id,
				organizationId: m.organizationId,
				createdAt: m.createdAt,
				userId: m.userId,
				role: m.role,
				user: { name: m.user.name, email: m.user.email, image: m.user.image },
			}
		}) ?? [],
)
const pendingMembers = computed<OrganizationMember[]>(() => {
	const organization = fetchOrganization.state.value.data?.data

	return (
		organization?.invitations
			.filter((inv) => inv.status === "pending")
			.map((inv) => {
				return {
					id: inv.id,
					organizationId: inv.organizationId,
					createdAt: inv.createdAt,
					invitationPending: true,
					// an inviter who has since left the workspace is no longer
					// listed, so whoever hands the link over stands in for them.
					invitationUrl: acceptInvitationUrl(config.public.appBaseURL, {
						id: inv.id,
						email: inv.email,
						inviter:
							organization.members.find((m) => m.userId === inv.inviterId)?.user
								.name ??
							fetchAuthSession.state.value.data?.data?.user.name ??
							"",
						organizationName: organization.name,
						organizationId: organization.id,
					}),
					role: inv.role,
					user: { name: extractNameFromEmail(inv.email), email: inv.email },
				}
			}) ?? []
	)
})
const lists = computed(() => [
	{
		key: "members",
		label: t("settings.workspace.members-label", {
			count: members.value.length,
		}),
		members: members.value,
	},
	...(pendingMembers.value.length > 0
		? [
				{
					key: "pending",
					label: t("settings.workspace.pending-label", {
						count: pendingMembers.value.length,
					}),
					members: pendingMembers.value,
				},
			]
		: []),
])

function handleMemberDelete(member: OrganizationMember) {
	emit("member-removal", member)
}

// an owner changes the roles of the other members, never their own. A
// pending invitation keeps the role it was sent with, because a new role
// needs a new invitation.
function canChangeRole(member: OrganizationMember) {
	return canRoleManage.value && !member.invitationPending && !isSelf(member)
}

function isSelf(member: OrganizationMember) {
	return member.userId === fetchAuthSession.state.value.data?.data?.user.id
}

async function changeMemberRole(member: OrganizationMember, role: unknown) {
	if (!isRole(role) || role === member.role) {
		return
	}

	const { error } = (await updateOrganizationMemberRole({
		memberId: member.id,
		role,
	})) as AuthResponse
	if (error) {
		showToastMessage(
			"error",
			t("settings.workspace.errors.toasts.role.title"),
			t("settings.workspace.errors.toasts.role.description"),
		)

		return
	}

	showToastMessage(
		"success",
		t("settings.workspace.success-messages.role.title"),
		{
			keypath: `settings.workspace.success-messages.role.description.${role}`,
			params: {
				name: member.user.name,
				role: t(`general.member-roles.${role}`),
			},
		},
	)
	await fetchOrganization.refetch()
}

async function copyInvitationLink(member: OrganizationMember) {
	if (!member.invitationUrl) {
		// NOCOV: the menu item renders only for a row that has a link.
		return
	}

	await navigator.clipboard.writeText(member.invitationUrl)
	showToastMessage("success", t("settings.workspace.invitation-link-copied"))
}

async function copyEmail(member: OrganizationMember) {
	await navigator.clipboard.writeText(member.user.email)
	showToastMessage("success", t("settings.workspace.email-copied"))
}
</script>
<template>
	<SettingsPage
		:title="$t('settings.workspace.members-title')"
		:description="$t('settings.workspace.members-description')"
		@back="emit('back')"
	>
		<template v-if="isDesktop && canRoleManage" #action>
			<ShadcnUiButton
				type="button"
				variant="ghost-plain"
				size="custom"
				class="h-7 gap-1.5 p-0 text-sm"
				@click="emit('invitation')"
			>
				<Icon name="lucide:user-round-plus" class="size-4" />
				{{ $t("settings.workspace.invitation-button") }}
			</ShadcnUiButton>
		</template>
		<div
			v-if="!isEmailEnabled && canRoleManage"
			class="mb-4 flex items-start gap-2 rounded-md border bg-background px-3 py-2 text-2sm text-muted-foreground"
		>
			<Icon name="lucide:mail-x" class="mt-0.25 size-3.5 shrink-0" />
			<p>{{ $t("settings.workspace.email-disabled-notice") }}</p>
		</div>
		<template v-for="(list, listIndex) in lists" :key="list.key">
			<SettingsSectionLabel :class="listIndex > 0 && 'mt-6'">
				{{ list.label }}
				<template
					v-if="list.key === 'members' && !isDesktop && canRoleManage"
					#action
				>
					<ShadcnUiButton
						type="button"
						variant="ghost-plain"
						size="custom"
						class="h-7 gap-1.5 p-0 text-sm"
						@click="emit('invitation')"
					>
						<Icon name="lucide:user-round-plus" class="size-4" />
						{{ $t("settings.workspace.invitation-button") }}
					</ShadcnUiButton>
				</template>
			</SettingsSectionLabel>
			<SettingsCard>
				<template v-for="(member, index) in list.members" :key="member.id">
					<div v-if="index > 0" class="my-3.5 h-px w-full bg-border" />
					<div class="flex items-center justify-between gap-4">
						<div class="flex min-w-0 items-center gap-2">
							<div
								v-if="member.invitationPending"
								class="flex size-7 shrink-0 items-center justify-center rounded-full border border-dashed border-ring"
							>
								<Icon
									name="mingcute:user-1-line"
									class="size-3.5 text-muted-foreground"
								/>
							</div>
							<ShadcnUiAvatar v-else class="size-7 shrink-0 border">
								<ShadcnUiAvatarImage
									v-if="member.user.image"
									:src="member.user.image"
									:alt="$t('settings.profile.image-alt')"
								/>
								<ShadcnUiAvatarFallback>
									<LazyDefaultAvatar
										kind="user"
										:seed="member.userId"
										decorative
									/>
								</ShadcnUiAvatarFallback>
							</ShadcnUiAvatar>
							<div class="flex min-w-0 flex-col">
								<div class="truncate text-sm">
									{{
										member.invitationPending
											? member.user.email
											: member.user.name
									}}
								</div>
								<div class="truncate text-2sm text-muted-foreground">
									{{
										member.invitationPending
											? $t("settings.workspace.invitation-pending-description")
											: member.user.email
									}}
								</div>
							</div>
						</div>
						<div class="flex shrink-0 items-center gap-2 md:gap-4">
							<SettingsDateColumn
								v-if="isDesktop"
								:label="
									member.invitationPending
										? $t('settings.workspace.invited-label')
										: $t('settings.workspace.joined-label')
								"
								:date="member.createdAt"
							/>
							<div v-if="isDesktop" class="w-18">
								<ShadcnUiSelect
									v-if="canChangeRole(member)"
									:model-value="member.role"
									@update:model-value="changeMemberRole(member, $event)"
								>
									<ShadcnUiSelectTrigger disable-default-styles as-child>
										<ShadcnUiButton
											variant="ghost-plain"
											size="custom"
											class="gap-0.5 text-2sm text-foreground"
										>
											{{ $t(`general.member-roles.${member.role}`) }}
											<Icon
												name="lucide:chevron-down"
												class="size-3.5 translate-y-0.25 text-muted-foreground"
											/>
										</ShadcnUiButton>
									</ShadcnUiSelectTrigger>
									<ShadcnUiSelectContent inside-modal class="max-w-72">
										<ShadcnUiSelectItem
											v-for="role in ROLES"
											:key="role"
											:value="role"
										>
											<div
												class="flex min-w-0 flex-col gap-0.5 whitespace-normal"
											>
												<span class="text-2sm text-popover-foreground">
													{{ $t(`general.member-roles.${role}`) }}
												</span>
												<span class="text-xs text-muted-foreground">
													{{ $t(`general.member-role-descriptions.${role}`) }}
												</span>
											</div>
										</ShadcnUiSelectItem>
									</ShadcnUiSelectContent>
								</ShadcnUiSelect>
								<span v-else class="text-2sm font-medium">
									{{ $t(`general.member-roles.${member.role}`) }}
								</span>
							</div>
							<ShadcnUiDropdownMenu>
								<ShadcnUiDropdownMenuTrigger as-child>
									<ShadcnUiButton
										type="button"
										variant="ghost"
										size="icon"
										:class="cn('size-5')"
									>
										<Icon name="lucide:ellipsis" />
										<span class="sr-only">
											{{
												$t(
													"settings.workspace.members-option-button-screen-reader-hint",
												)
											}}
										</span>
									</ShadcnUiButton>
								</ShadcnUiDropdownMenuTrigger>
								<ShadcnUiDropdownMenuContent
									side="bottom"
									align="end"
									loop
									inside-modal
								>
									<!-- a narrow row has no room for the role, so the role moves here -->
									<template v-if="!isDesktop">
										<ShadcnUiDropdownMenuSub>
											<ShadcnUiDropdownMenuSubTrigger>
												<div class="flex w-full items-center gap-1.5">
													<Icon name="lucide:user-round-cog" />
													<span>
														{{
															$t("settings.workspace.member-options.role.title")
														}}
													</span>
												</div>
											</ShadcnUiDropdownMenuSubTrigger>
											<ShadcnUiDropdownMenuSubContent class="max-w-72">
												<ShadcnUiDropdownMenuItem
													v-for="role in ROLES"
													:key="role"
													:active="role === member.role"
													:disabled="!canChangeRole(member)"
													@click="changeMemberRole(member, role)"
												>
													<div class="flex min-w-0 flex-1 flex-col gap-0.5">
														<span class="text-2sm text-popover-foreground">
															{{ $t(`general.member-roles.${role}`) }}
														</span>
														<span class="text-xs text-muted-foreground">
															{{
																$t(`general.member-role-descriptions.${role}`)
															}}
														</span>
													</div>
												</ShadcnUiDropdownMenuItem>
											</ShadcnUiDropdownMenuSubContent>
										</ShadcnUiDropdownMenuSub>
										<ShadcnUiDropdownMenuSeparator />
									</template>
									<ShadcnUiDropdownMenuItem @click="copyEmail(member)">
										<Icon name="lucide:copy" />
										<span>
											{{
												$t("settings.workspace.member-options.copy-email.title")
											}}
										</span>
									</ShadcnUiDropdownMenuItem>
									<ShadcnUiDropdownMenuItem
										v-if="canRoleManage && member.invitationUrl"
										@click="copyInvitationLink(member)"
									>
										<Icon name="lucide:link" />
										<span>
											{{
												$t("settings.workspace.member-options.copy-link.title")
											}}
										</span>
									</ShadcnUiDropdownMenuItem>
									<ShadcnUiDropdownMenuItem
										v-if="canRoleManage && !isSelf(member)"
										variant="destructive"
										@click="handleMemberDelete(member)"
									>
										<Icon name="lucide:user-round-x" />
										<span>
											{{
												member.invitationPending
													? $t("settings.workspace.member-options.revoke.title")
													: $t("settings.workspace.member-options.delete.title")
											}}
										</span>
									</ShadcnUiDropdownMenuItem>
								</ShadcnUiDropdownMenuContent>
							</ShadcnUiDropdownMenu>
						</div>
					</div>
				</template>
			</SettingsCard>
		</template>
		<p
			v-if="maxOrganizationMembers !== null"
			class="mt-2 text-xs text-muted-foreground"
		>
			{{
				$t("settings.workspace.members-limit", {
					current: members.length + pendingMembers.length,
					max: maxOrganizationMembers,
				})
			}}
		</p>
	</SettingsPage>
</template>
