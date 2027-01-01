<script lang="ts" setup>
import AppsPage from "./apps/AppsPage.vue"
import DataSourcesPage from "./data-sources/DataSourcesPage.vue"
import GeneralPage from "./general/GeneralPage.vue"
import McpPage from "./mcp/McpPage.vue"
import MembersPage from "./members/MembersPage.vue"
import type { OrganizationMember } from "./members/workspace"
import type { SettingsNavGroup, SettingsPageID } from "./pages"
import ProfilePage from "./profile/ProfilePage.vue"
import TeamsPage from "./teams/TeamsPage.vue"

const PAGE_COMPONENTS = {
	profile: ProfilePage,
	general: GeneralPage,
	members: MembersPage,
	teams: TeamsPage,
	"data-sources": DataSourcesPage,
	mcp: McpPage,
	apps: AppsPage,
}

let pageListFocus: HTMLElement | null = null

const open = defineModel<boolean | "org-members" | "github" | "data-sources">({
	default: false,
})
const emit = defineEmits<{
	(e: "refresh-organization-slug"): void
}>()

const { t } = useI18n({ useScope: "global" })
const { isAnyAppEnabled, isMcpEnabled } = useCapabilitiesAPI()
const isDesktop = useMediaQuery("(min-width: 768px)")
const openAction = ref<
	| null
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
>(null)
const actionOpts = ref<
	| OrganizationMember
	| DataSourceType
	| DataSource
	| AccessGroup
	| MCPClient
	| null
>(null)
const selectedPage = ref<SettingsPageID | null>(null)
const content = useTemplateRef<HTMLElement>("content")
const groups = computed<SettingsNavGroup[]>(() => [
	{
		title: t("settings.groups.account"),
		pages: [
			{
				id: "profile",
				title: t("settings.profile.title"),
				icon: "mingcute:user-1-line",
			},
		],
	},
	{
		title: t("settings.groups.workspace"),
		pages: [
			{
				id: "general",
				title: t("settings.workspace.general-title"),
				icon: "mingcute:settings-4-line",
			},
			{
				id: "members",
				title: t("settings.workspace.members-title"),
				icon: "mingcute:group-line",
				iconClass: "scale-112",
			},
			{
				id: "teams",
				title: t("settings.teams.nav-label"),
				icon: "lucide:network",
			},
		],
	},
	{
		title: t("settings.groups.connections"),
		pages: [
			{
				id: "data-sources",
				title: t("settings.data-sources.nav-label"),
				icon: "mingcute:coin-2-line",
				iconClass: "scale-112",
			},
			...(isMcpEnabled.value
				? [
						{
							id: "mcp" as const,
							title: t("settings.mcp.title"),
							icon: "mingcute:plugin-line",
						},
					]
				: []),
			...(isAnyAppEnabled.value
				? [
						{
							id: "apps" as const,
							title: t("settings.apps.title"),
							icon: "mingcute:grid-line",
							iconClass: "scale-112",
						},
					]
				: []),
		],
	},
])

// without a selected page a narrow modal shows the page list. A wide one
// has no list, so it shows the first page.
const activePage = computed(() => {
	const selected = groups.value
		.flatMap((group) => group.pages)
		.find((page) => page.id === selectedPage.value)
	if (selected) {
		return selected.id
	}

	return isDesktop.value ? "profile" : null
})

watchImmediate(open, (val) => {
	switch (val) {
		case false:
			return
		case "org-members":
			selectedPage.value = "members"
			return
		case "github":
			selectedPage.value = "apps"
			return
		case "data-sources":
			selectedPage.value = "data-sources"
			return
		default:
			selectedPage.value = null
	}
})

// an inert page list cannot hold focus, so focus moves to the content.
// It returns to the picked row when the user goes back.
async function openFromPageList(page: SettingsPageID) {
	pageListFocus =
		document.activeElement instanceof HTMLElement
			? document.activeElement
			: null
	selectedPage.value = page

	await nextTick()
	content.value?.focus()
}

// a deep link opens a page without passing the list, and a resize rebuilds
// the list, so the picked row may be gone. The first row takes focus then.
async function returnToPageList() {
	selectedPage.value = null

	await nextTick()
	const target = pageListFocus?.isConnected
		? pageListFocus
		: content.value?.querySelector<HTMLElement>("nav button")
	target?.focus()
}
</script>
<template>
	<ShadcnUiDialog :open="!!open" @update:open="(val) => (open = val)">
		<ShadcnUiDialogContent
			class="flex h-[90dvh] w-[90dvw] overflow-hidden p-0 text-foreground outline-none md:h-180 md:max-h-[80dvh] md:max-w-260"
			@open-auto-focus.prevent
			@interact-outside="
				(event) => {
					const target = event.target as HTMLElement
					if (target?.closest('[data-sonner-toaster]')) {
						return event.preventDefault()
					}
				}
			"
		>
			<SettingsActionModal
				v-model="openAction"
				:opts="actionOpts"
				@refresh-organization-slug="emit('refresh-organization-slug')"
			/>
			<ShadcnUiDialogDescription class="sr-only">
				{{ $t("settings.description") }}
			</ShadcnUiDialogDescription>
			<SettingsSidebar
				v-if="isDesktop"
				:groups="groups"
				:active-page="activePage"
				@select="(page) => (selectedPage = page)"
			/>
			<div
				ref="content"
				tabindex="-1"
				class="relative min-w-0 flex-1 overflow-hidden outline-none"
			>
				<SettingsPageList
					v-if="!isDesktop"
					:groups="groups"
					:inert="activePage ? true : undefined"
					@select="openFromPageList"
				/>
				<!-- a page lives until the dialog closes, so it can finish what it
					started after the user leaves it -->
				<Transition v-bind="defaultTransitionProps" :css="!isDesktop">
					<KeepAlive>
						<component
							:is="PAGE_COMPONENTS[activePage]"
							v-if="activePage"
							:key="activePage"
							class="absolute inset-0 bg-background"
							@back="returnToPageList"
							@email-change="openAction = 'email-change'"
							@password-change="openAction = 'password-change'"
							@account-deletion="openAction = 'account-deletion'"
							@url-change="openAction = 'url-change'"
							@invitation="openAction = 'workspace-invitation'"
							@member-removal="
								(member: OrganizationMember) => {
									openAction = 'workspace-member-removal'
									actionOpts = member
								}
							"
							@data-source-creation="
								(type: DataSourceType) => {
									openAction = 'data-source-creation'
									actionOpts = type
								}
							"
							@data-source-update="
								(ds: DataSource) => {
									openAction = 'data-source-update'
									actionOpts = ds
								}
							"
							@team-creation="openAction = 'team-creation'"
							@team-deletion="
								(team: AccessGroup) => {
									openAction = 'team-deletion'
									actionOpts = team
								}
							"
							@data-source-removal="
								(ds: DataSource) => {
									openAction = 'data-source-removal'
									actionOpts = ds
								}
							"
							@mcp-client-update="
								(client: MCPClient) => {
									openAction = 'mcp-client-update'
									actionOpts = client
								}
							"
							@mcp-client-removal="
								(client: MCPClient) => {
									openAction = 'mcp-client-removal'
									actionOpts = client
								}
							"
						/>
					</KeepAlive>
				</Transition>
			</div>
			<ShadcnUiButton
				variant="ghost-plain"
				class="absolute top-4.5 right-6 p-0 md:top-3.5 md:right-5"
				@click="open = false"
			>
				<Icon name="lucide:x" size="1.3rem" />
				<span class="sr-only">
					{{ $t("general.modal-close-screen-reader-hint") }}
				</span>
			</ShadcnUiButton>
		</ShadcnUiDialogContent>
	</ShadcnUiDialog>
</template>
