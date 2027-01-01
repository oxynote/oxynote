<script lang="ts" setup>
import EmailChangeAction from "./profile/EmailChangeAction.vue"
import PasswordChangeAction from "./profile/PasswordChangeAction.vue"
import WorkspaceInvitationAction from "./members/WorkspaceInvitationAction.vue"
import WorkspaceMemberRemovalAction from "./members/WorkspaceMemberRemovalAction.vue"
import DataSourceUpsertAction from "./data-sources/DataSourceUpsertAction.vue"
import DataSourceRemovalAction from "./data-sources/DataSourceRemovalAction.vue"
import WorkspaceURLChangeAction from "./general/WorkspaceURLChangeAction.vue"
import McpClientRemovalAction from "./mcp/McpClientRemovalAction.vue"
import McpClientUpdateAction from "./mcp/McpClientUpdateAction.vue"
import type { OrganizationMember } from "./members/workspace"
import AccountDeletionAction from "./profile/AccountDeletionAction.vue"
import TeamCreationAction from "./teams/TeamCreationAction.vue"
import TeamDeletionAction from "./teams/TeamDeletionAction.vue"

const props = defineProps<{
	opts?:
		| OrganizationMember
		| DataSourceType
		| DataSource
		| AccessGroup
		| MCPClient
		| null
}>()
const openType = defineModel<
	| "email-change"
	| "password-change"
	| "account-deletion"
	| "url-change"
	| "workspace-invitation"
	| "workspace-member-removal"
	| "data-source-creation"
	| "data-source-update"
	| "data-source-removal"
	| "mcp-client-update"
	| "mcp-client-removal"
	| "team-creation"
	| "team-deletion"
	| null
>({
	default: null,
})
const emit = defineEmits<{
	(e: "refresh-organization-slug"): void
}>()

const open = computed({
	get: () => openType.value !== null,
	set: (val: boolean) => {
		if (!val) {
			openType.value = null
		}
	},
})
const { t } = useI18n({ useScope: "global" })
const { fetchOrganization, hasPassword } = useAuthSession()
const { maxOrganizationMembers } = useAuthAPI()
const isMaxMembersReached = computed(() => {
	const org = fetchOrganization.state.value.data?.data
	if (!org || maxOrganizationMembers.value === null) {
		return false
	}

	return (
		org.members.length +
			org.invitations.filter((inv) => inv.status === "pending").length >=
		maxOrganizationMembers.value
	)
})

const action = computed(() => {
	switch (openType.value) {
		case "email-change":
			return {
				title: t("settings.action-modals.email-change.title"),
				component: EmailChangeAction,
			}
		case "password-change":
			return {
				title: hasPassword.value
					? t("settings.action-modals.password-change.title")
					: t("settings.action-modals.password-change.title-set"),
				component: PasswordChangeAction,
			}
		case "account-deletion":
			return {
				title: t("settings.action-modals.account-deletion.title"),
				component: AccountDeletionAction,
			}
		case "url-change":
			return {
				title: t("settings.action-modals.workspace-url-change.title"),
				component: WorkspaceURLChangeAction,
			}
		case "workspace-invitation":
			return {
				title: isMaxMembersReached.value
					? t(
							"settings.action-modals.workspace-invitation.title-max-members-reached",
						)
					: t("settings.action-modals.workspace-invitation.title"),
				component: WorkspaceInvitationAction,
			}
		case "workspace-member-removal":
			// eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- the cast hides that opts can still hold a DataSource here, so the user check is a real runtime guard
			if (!props.opts || !(props.opts as OrganizationMember).user) {
				return null
			}

			return {
				title: (props.opts as OrganizationMember).invitationPending
					? t("settings.action-modals.workspace-invitation-revocation.title")
					: t("settings.action-modals.workspace-member-removal.title"),
				component: WorkspaceMemberRemovalAction,
				opts: {
					member: props.opts as OrganizationMember,
				},
			}
		case "data-source-creation":
			if (!props.opts) {
				return null
			}

			return {
				title: t(
					`settings.action-modals.data-source-upsert.title.creation.${props.opts as DataSourceType}`,
				),
				logo: props.opts as DataSourceType,
				component: DataSourceUpsertAction,
				opts: {
					creationType: props.opts as DataSourceType,
				},
			}
		case "data-source-update":
			if (!props.opts) {
				return null
			}

			return {
				title: t(
					`settings.action-modals.data-source-upsert.title.update.${(props.opts as DataSource).type}`,
				),
				logo: (props.opts as DataSource).type,
				component: DataSourceUpsertAction,
				opts: {
					updateTarget: props.opts as DataSource,
				},
			}
		case "data-source-removal":
			if (!props.opts) {
				return null
			}

			return {
				title: t(
					`settings.action-modals.data-source-removal.title.${(props.opts as DataSource).type}`,
				),
				component: DataSourceRemovalAction,
				opts: {
					data: props.opts as DataSource,
				},
			}
		case "mcp-client-update":
			if (!props.opts) {
				return null
			}

			return {
				title: t("settings.action-modals.mcp-client-update.title"),
				component: McpClientUpdateAction,
				opts: {
					client: props.opts as MCPClient,
				},
			}
		case "mcp-client-removal":
			if (!props.opts) {
				return null
			}

			return {
				title: t("settings.action-modals.mcp-client-removal.title"),
				component: McpClientRemovalAction,
				opts: {
					client: props.opts as MCPClient,
				},
			}
		case "team-creation":
			return {
				title: t("settings.action-modals.team-creation.title"),
				component: TeamCreationAction,
			}
		case "team-deletion":
			if (!props.opts) {
				return null
			}

			return {
				title: t("settings.action-modals.team-deletion.title"),
				component: TeamDeletionAction,
				opts: {
					team: props.opts as AccessGroup,
				},
			}
		default:
			return null
	}
})
</script>
<template>
	<ShadcnUiDialog v-model:open="open">
		<ShadcnUiDialogContent
			v-if="openType && action"
			class="max-h-[76.5dvh] w-[85dvw] overflow-y-auto p-0 text-foreground sm:w-110 md:max-h-[min(38.25rem,68dvh)]"
			@interact-outside="
				(event) => {
					const target = event.target as HTMLElement
					if (target?.closest('[data-sonner-toaster]')) {
						return event.preventDefault()
					}
				}
			"
		>
			<div class="flex flex-col gap-8 p-6">
				<div class="flex min-h-0 flex-col gap-3">
					<ShadcnUiDialogHeader>
						<div class="flex items-center gap-1.25">
							<DataSourceLogo
								v-if="action.logo"
								:type="action.logo"
								aria-hidden="true"
								class="size-7 border"
							/>
							<ShadcnUiDialogTitle class="text-base">
								{{ action.title }}
							</ShadcnUiDialogTitle>
						</div>
						<ShadcnUiButton
							variant="ghost-plain"
							class="absolute top-1/2 right-0 shrink-0 -translate-y-1/2 p-0"
							@click="open = false"
						>
							<Icon name="lucide:x" size="1rem" />
							<span class="sr-only">
								{{ $t("general.modal-close-screen-reader-hint") }}
							</span>
						</ShadcnUiButton>
					</ShadcnUiDialogHeader>
					<component
						:is="action.component"
						v-bind="action.opts"
						@close="open = false"
						@refresh-organization-slug="emit('refresh-organization-slug')"
					/>
				</div>
			</div>
		</ShadcnUiDialogContent>
	</ShadcnUiDialog>
</template>
