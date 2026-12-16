<script lang="ts" setup>
import {
	documentTreePath,
	extractDocumentTreeElement,
	processDocumentTree,
	processTagTree,
	type PlainActionFn,
	type SidebarItem,
	type SidebarItemAction,
	type SidebarItemCreate,
	type SidebarItemLocationUpdate,
} from "./sidebar"
import SidebarNestedGroup from "./SidebarNestedGroup.vue"
import TagEditMenu from "./TagEditMenu.vue"
import { showRequestErrorToast, showToastMessage } from "./toast"
import { useSidebar } from "#layers/ui/app/components/shadcn/ui/sidebar"
import { cn } from "#layers/ui/app/lib/utils"

const props = defineProps<{
	allInitialSectionsLoaded: boolean
	notificationSidebarOpen: boolean
	variableSidebarOpen?: boolean
	variableEditing?: boolean
	variableUsage?: { usedOnCurrentPage: number; total: number }
}>()
const emit = defineEmits<{
	(
		e:
			| "initial-load-complete"
			| "toggle-notifications"
			| "toggle-variables"
			| "toggle-search"
			| "toggle-shortcuts"
			| "toggle-settings"
			| "open-import",
	): void
	(e: "open-settings", target: "org-members"): void
	(e: "delete-document" | "duplicate-document", id: string): void
	(e: "delete-tag", tag: { id: string; name: string }): void
	(e: "create-document", parentId: string | null): void
}>()

const { t } = useI18n({ useScope: "global" })
const config = useRuntimeConfig()
const { osType } = useDetectHost()
const { fetchDocumentTree, updateDocumentTree } = useDocumentAPI()
const { fetchTagTree, updateTagTree, updateTagVisibility, unassignBranchTag } =
	useTagAPI()
const { fetchVariables } = useVariableAPI()
const { fetchOrganization, safeSignOut, canRoleManage } = useAuthSession()
const { canManage } = useAccessAPI()
const { refetchDocumentAccessRules } = useDocumentAccessAPI()
const { fetchGitHubConnectionStatus, gitHubConfigured, fetchGitHubInstallURL } =
	useGitHubAPI()
const { fetchSlackConnectionStatus, slackConfigured, fetchSlackInstallURL } =
	useSlackAPI()
const { useFetchNotificationCount } = useNotificationAPI()
const fetchNotificationCount = useFetchNotificationCount({ read: false })
const editorStore = useEditorStore()
const { openExternalLink } = useExternalLinks()
const collapseOpen = useSidebarCollapseState()
const {
	spotlight,
	shownSpotlight,
	newRelease,
	newReleaseRowOpen,
	closeStarSpotlight,
	collapseUpdateSpotlight,
} = useSidebarSpotlights()
const wsState = useWebSocketStateStore()
let unsubWsTreeChange: (() => void) | null | undefined = null
let unsubWsTagTreeChange: (() => void) | null | undefined = null
let unsubWsVariablesChange: (() => void) | null | undefined = null
let unsubWsAccessChange: (() => void) | null | undefined = null
let unsubWsDocumentAccessChange: (() => void) | null | undefined = null
let initialLoadComplete = false

const { toggleSidebar } = useSidebar()
useShortcut(SHORTCUT_ACTIONS.toggleSidebar.keyboardKey, () => {
	toggleSidebar()
})
useShortcut(SHORTCUT_ACTIONS.searchForDocuments.keyboardKey, () => {
	emit("toggle-search")
})
useShortcut(SHORTCUT_ACTIONS.toggleInbox.keyboardKey, () => {
	emit("toggle-notifications")
})
useShortcut(SHORTCUT_ACTIONS.toggleVariables.keyboardKey, () => {
	emit("toggle-variables")
})
useShortcut(SHORTCUT_ACTIONS.createNewDocument.keyboardKey, () => {
	handleCreate({ parentId: null })
})
useShortcut(SHORTCUT_ACTIONS.toggleSettings.keyboardKey, () => {
	toggleSettings()
})
useShortcut(SHORTCUT_ACTIONS.toggleShortcuts.keyboardKey, () => {
	emit("toggle-shortcuts")
})

interface Section {
	id: string
	heading?: string
	headingAction?: {
		title: string
		icon: string
		shortcutTooltip?: {
			keyboardKey: { macOS: string; other: string }
			i18nKey: string | null
		}
		fn: PlainActionFn
	}
	isEmptyAfterLoad?: boolean
	// shown in place of the rows while the section has none
	emptyMessage?: string
	items: SidebarItem[]
	onUpdateLocation?: (data: SidebarItemLocationUpdate) => void | Promise<void>
}

const canManageTags = canManage("tags")
const sections = computed<Section[]>(() => {
	const topSection: Section = {
		id: "top",
		// no group heading
		items: [],
	}
	const rootItems: Section[] = [
		topSection,
		{
			id: "workspace",
			heading: t("sidebar.sections.main-workspace.heading"),
			headingAction: {
				title: t("sidebar.sections.main-workspace.heading-action-title"),
				icon: "lucide:plus",
				shortcutTooltip: SHORTCUT_ACTIONS.createNewDocument,
				fn: () => {
					handleCreate({ parentId: null })
				},
			},
			items: processDocumentTree(
				fetchDocumentTree.data.value ?? [],
				editorStore.activeDocumentId,
				t("sidebar.item-placeholder-name"),
				fetchOrganization.data.value?.data?.name || "",
				documentActions,
				openRestrictedDocument,
				{
					move: t("sidebar.errors.move-not-allowed"),
					topLevel: t("sidebar.errors.move-to-top-level-not-allowed"),
					target: t("sidebar.errors.move-target-not-allowed"),
				},
			),
			isEmptyAfterLoad:
				!fetchDocumentTree.data.value?.length &&
				!fetchDocumentTree.isPending.value,
			onUpdateLocation: handleDocumentLocationUpdate,
		},
	]
	const tagItems = processTagTree(
		fetchTagTree.data.value ?? [],
		editorStore.activeDocumentId,
		fetchOrganization.data.value?.data?.name || "",
		tagActions,
		taggedDocumentActions,
		canManageTags.value,
		openRestrictedDocument,
	)

	// the section stays as long as the organization has any tag at all: it
	// carries the control that brings a hidden one back, and hiding the
	// last visible tag would otherwise take that control with it.
	if (fetchTagTree.data.value?.length) {
		rootItems.push({
			id: "tags",
			heading: t("sidebar.sections.tags.heading"),
			// the tree has answered by the time this section exists, so no
			// rows means every tag is hidden rather than still on its way
			isEmptyAfterLoad: true,
			emptyMessage: t("sidebar.sections.tags.all-hidden"),
			items: tagItems,
			onUpdateLocation: handleTagLocationUpdate,
		})
	}

	const topSectionItems: SidebarItem[] = [
		{
			id: "search-button",
			name: t("sidebar.sections.top.search-button"),
			icon: "lucide:search",
			onClick: () => {
				emit("toggle-search")
			},
			acceptsChildren: false,
			active: false,
			draggable: false,
			actions: [],
			shortcutTooltip: SHORTCUT_ACTIONS.searchForDocuments,
			children: null,
		},
		{
			id: "inbox",
			name: t("sidebar.sections.top.inbox"),
			count: fetchNotificationCount.data.value?.count || 0,
			icon: "lucide:inbox",
			onClick: () => {
				emit("toggle-notifications")
			},
			acceptsChildren: false,
			active: props.notificationSidebarOpen,
			draggable: false,
			actions: [],
			shortcutTooltip: SHORTCUT_ACTIONS.toggleInbox,
			children: null,
		},
		{
			id: "variables",
			name: t("sidebar.sections.top.variables"),
			count: props.variableUsage?.usedOnCurrentPage,
			countTooltip: props.variableUsage
				? t("sidebar.sections.top.variables-usage", {
						"used-on-current-page": props.variableUsage.usedOnCurrentPage,
						total: props.variableUsage.total,
					})
				: undefined,
			icon: "mingcute:braces-line",
			onClick: () => {
				emit("toggle-variables")
			},
			acceptsChildren: false,
			active: props.variableSidebarOpen,
			disabled: props.variableEditing,
			shortcutTooltip: SHORTCUT_ACTIONS.toggleVariables,
			draggable: false,
			actions: [],
			children: null,
		},
	]

	topSection.items = topSectionItems
	const nextStepsItems: SidebarItem[] = []

	if (
		!fetchOrganization.state.value.data?.data?.members ||
		fetchOrganization.state.value.data.data.members.length <= 1
	) {
		nextStepsItems.push({
			id: "invite-team-members",
			name: t("sidebar.sections.next-steps.items.invite-team-members"),
			icon: "mingcute:user-add-fill",
			onClick: () => {
				emit("open-settings", "org-members")
			},
			acceptsChildren: false,
			active: false,
			draggable: false,
			actions: [],
			prefetchUrlOnInteraction: false,
			localOptimisticInsert: false,
			children: null,
		})
	}

	if (
		canRoleManage.value &&
		gitHubConfigured.value &&
		!fetchGitHubConnectionStatus.data.value?.connected
	) {
		nextStepsItems.push({
			id: "connect-github",
			name: t("sidebar.sections.next-steps.items.connect-github"),
			icon: "simple-icons:github",
			onClick: async () => {
				await installGitHub()
			},
			acceptsChildren: false,
			active: false,
			draggable: false,
			actions: [],
			prefetchUrlOnInteraction: false,
			localOptimisticInsert: false,
			children: null,
		})
	}

	if (
		canRoleManage.value &&
		slackConfigured.value &&
		!fetchSlackConnectionStatus.data.value?.connected
	) {
		nextStepsItems.push({
			id: "connect-slack",
			name: t("sidebar.sections.next-steps.items.connect-slack"),
			icon: "simple-icons:slack",
			onClick: async () => {
				await installSlack()
			},
			acceptsChildren: false,
			active: false,
			draggable: false,
			actions: [],
			prefetchUrlOnInteraction: false,
			localOptimisticInsert: false,
			children: null,
		})
	}

	if (nextStepsItems.length) {
		rootItems.push({
			id: "next-steps",
			heading: t("sidebar.sections.next-steps.heading"),
			items: nextStepsItems,
		})
	}

	return rootItems
})

onBeforeMount(() => {
	void fetchDocumentTree.refresh()
	void fetchTagTree.refresh()
	void fetchOrganization.refresh()
	void fetchNotificationCount.refresh()
})
onMounted(() => {
	unsubWsTreeChange = wsState.state?.subscribe(
		WS_DOCUMENT_TREE_CHANGE_TOPIC,
		() => {
			void fetchDocumentTree.refetch()
		},
	)
	unsubWsTagTreeChange = wsState.state?.subscribe(
		WS_TAG_TREE_CHANGE_TOPIC,
		() => {
			void fetchTagTree.refetch()
		},
	)
	// the charts on every page read the variables, not only their panel
	unsubWsVariablesChange = wsState.state?.subscribe(
		WS_VARIABLES_CHANGE_TOPIC,
		() => {
			void fetchVariables.refetch()
		},
	)
	// a workspace role can change the access to any document, and the access
	// panel shows cached rules as soon as it opens
	unsubWsAccessChange = wsState.state?.subscribe(WS_ACCESS_CHANGE_TOPIC, () => {
		void refetchDocumentAccessRules(null)
	})
})
onUnmounted(() => {
	unsubWsTreeChange?.()
	unsubWsTagTreeChange?.()
	unsubWsVariablesChange?.()
	unsubWsAccessChange?.()
	unsubWsDocumentAccessChange?.()
})

if (import.meta.client) {
	watchImmediate(
		() => editorStore.activeDocumentId,
		(docId) => {
			unsubWsDocumentAccessChange?.()
			unsubWsDocumentAccessChange = null
			if (!docId) {
				return
			}

			unsubWsDocumentAccessChange = wsState.state?.subscribe(
				makeWsDocumentAccessChangeTopic(docId),
				() => {
					void refetchDocumentAccessRules(docId)
				},
			)
			// rules cached on an earlier visit missed the changes made since
			void refetchDocumentAccessRules(docId)
		},
	)
	watchImmediate(
		() =>
			sections.value.every(
				(section) => section.items.length > 0 || section.isEmptyAfterLoad,
			),
		(v) => {
			if (v && !initialLoadComplete) {
				emit("initial-load-complete")
				initialLoadComplete = true
			}
		},
	)
}

function toggleSettings() {
	emit("toggle-settings")
}

async function handleLogout() {
	const res = (await safeSignOut()) as AuthResponse
	if (res.error) {
		showToastMessage("error", t("sidebar.errors.signout-failed"))
		return
	}

	void navigateTo({ name: "login" })
}

function handleCreate(data: SidebarItemCreate) {
	emit("create-document", data.parentId)
}

// a copy lands next to the document, so duplicating needs the parent's
// permission to add a page. Any member may add a top-level page.
function documentActions(
	elem: DocumentTreeElement,
	parent: DocumentTreeElement | null,
): SidebarItemAction[] {
	const actions: SidebarItemAction[] = []

	if (!parent || documentPermissions(parent.role).canAddChildDocument) {
		actions.push({
			id: "duplicate-page",
			name: t("sidebar.item-dropdown-menu-buttons.duplicate-page"),
			icon: "mingcute:copy-2-line",
			fn: () => {
				emit("duplicate-document", elem.id)
			},
		})
	}

	const permissions = documentPermissions(elem.role)
	if (permissions.canAddChildDocument) {
		actions.push({
			id: "add-sub-page",
			name: t("sidebar.item-dropdown-menu-buttons.add-sub-page"),
			icon: "lucide:file-plus",
			fn: () => {
				emit("create-document", elem.id)
			},
		})
	}

	if (permissions.canDeleteDocument) {
		actions.push({
			id: "delete-page",
			name: t("sidebar.item-dropdown-menu-buttons.delete-page"),
			icon: "lucide:trash-2",
			fn: () => {
				emit("delete-document", elem.id)
			},
		})
	}

	return actions
}

// a hidden document cannot be opened, so the closest document below it opens
// instead, with the rows above that document open
function openRestrictedDocument(documentId: string) {
	const tree = fetchDocumentTree.data.value ?? []

	const target = firstOpenableDocument(
		extractDocumentTreeElement(tree, documentId)?.children ?? [],
	)
	if (!target) {
		return
	}

	for (const elem of documentTreePath(tree, target.id).slice(0, -1)) {
		collapseOpen.value[elem.id] = 1
	}

	const orgName = fetchOrganization.data.value?.data?.name || ""
	void navigateTo(
		`/${createNameSlug(orgName)}/${createNameSlugWithId(target.documentName, target.id)}`,
	)
}

function handleTagVisibilityToggle(tag: TagTreeElement) {
	void handleTagVisibilityUpdate(tag.id, { hidden: !tag.hidden })
}

function tagActions(tag: TagTreeElement): SidebarItemAction[] {
	const actions: SidebarItemAction[] = [
		{
			id: "edit-tag",
			name: t("sidebar.item-dropdown-menu-buttons.edit-tag"),
			icon: "mingcute:pencil-line",
			menu: {
				component: TagEditMenu,
				props: { tag: tag },
			},
		},
		{
			id: "hide-tag",
			name: t("sidebar.item-dropdown-menu-buttons.hide-tag"),
			icon: "lucide:eye-off",
			fn: async () => {
				await handleTagVisibilityUpdate(tag.id, { hidden: true })
			},
		},
		{
			id: "delete-tag",
			name: t("sidebar.item-dropdown-menu-buttons.delete-tag"),
			icon: "lucide:trash-2",
			fn: () => {
				emit("delete-tag", { id: tag.id, name: tag.tagName })
			},
		},
	]

	// hiding a tag changes only the reader's own sidebar, so a member who
	// does not manage tags keeps that one
	return canManageTags.value
		? actions
		: actions.filter((action) => action.id === "hide-tag")
}

function taggedDocumentActions(
	documentId: string,
	defaultBranchId: string,
	tagId: string,
): SidebarItemAction[] {
	return [
		{
			id: "remove-tag",
			name: t("sidebar.item-dropdown-menu-buttons.remove-tag"),
			icon: "lucide:x",
			fn: async () => {
				await handleDocumentTagRemoval(documentId, defaultBranchId, tagId)
			},
		},
	]
}

async function handleTagVisibilityUpdate(id: string, req: { hidden: boolean }) {
	try {
		await updateTagVisibility.mutateAsync({ id: id, req: req })
	} catch {
		showToastMessage("error", t("sidebar.errors.update-tag-failed"))
	}
}

// the tree lists a document under a tag by its default branch, so that is
// the branch the row's action detaches
async function handleDocumentTagRemoval(
	documentId: string,
	defaultBranchId: string,
	tagId: string,
) {
	try {
		await unassignBranchTag.mutateAsync({
			documentId: documentId,
			branchId: defaultBranchId,
			tagId: tagId,
		})
	} catch (err) {
		showRequestErrorToast(err, t("sidebar.errors.remove-document-tag-failed"))
	}
}

async function handleDocumentLocationUpdate(data: SidebarItemLocationUpdate) {
	try {
		await updateDocumentTree.mutateAsync({
			id: data.id,
			parentId: data.parentId,
			insertBeforeId: data.insertBeforeId,
		})
	} catch (err) {
		// a move that races a change to the document's access is refused
		const code = (err as { data?: { code?: unknown } | null }).data?.code

		showRequestErrorToast(
			err,
			t("sidebar.errors.update-tree-failed"),
			code === DOCUMENT_ACCESS_RULES_CHANGED_CODE
				? t("sidebar.errors.move-rules-changed")
				: undefined,
		)
	}
}

async function handleTagLocationUpdate(data: SidebarItemLocationUpdate) {
	try {
		await updateTagTree.mutateAsync({
			id: data.id,
			insertBeforeId: data.insertBeforeId,
		})
	} catch (err) {
		showRequestErrorToast(err, t("sidebar.errors.update-tags-failed"))
	}
}

async function installGitHub() {
	try {
		const result = await fetchGitHubInstallURL()
		openExternalLink(result.url)
	} catch (err) {
		showRequestErrorToast(
			err,
			t("settings.apps.github.errors.install.title"),
			t("settings.apps.github.errors.install.description"),
		)
	}
}

async function installSlack() {
	try {
		const result = await fetchSlackInstallURL()
		openExternalLink(result.url)
	} catch (err) {
		showRequestErrorToast(
			err,
			t("settings.apps.slack.errors.install.title"),
			t("settings.apps.slack.errors.install.description"),
		)
	}
}
</script>
<template>
	<ShadcnUiSidebar :disable-resize-handle="!props.allInitialSectionsLoaded">
		<Transition v-bind="defaultTransitionProps">
			<div
				v-if="props.allInitialSectionsLoaded"
				class="flex h-full w-full flex-col"
			>
				<ShadcnUiSidebarHeader class="shrink-0 pb-0">
					<ShadcnUiSidebarMenu>
						<AppSidebarHeader
							:workspace-name="fetchOrganization.data?.value?.data?.name"
							:avatar="{
								src: fetchOrganization.data?.value?.data?.logo || '',
								alt: $t('sidebar.logo-alt'),
								seed: fetchOrganization.data?.value?.data?.id || '',
							}"
							@create-new-item="handleCreate({ parentId: null })"
							@log-out="handleLogout"
							@open-settings="toggleSettings"
							@open-import="emit('open-import')"
						/>
					</ShadcnUiSidebarMenu>
				</ShadcnUiSidebarHeader>
				<ShadcnUiSidebarContent>
					<ShadcnUiSidebarGroup v-for="section in sections" :key="section.id">
						<ShadcnUiSidebarGroupLabel v-if="section.heading">
							{{ section.heading }}
						</ShadcnUiSidebarGroupLabel>
						<ShortcutTooltip
							v-if="section.heading && section.headingAction"
							side="bottom"
							:shortcut="section.headingAction.shortcutTooltip"
						>
							<ShadcnUiSidebarGroupAction @click="section.headingAction.fn">
								<Icon :name="section.headingAction.icon" />
								<span class="sr-only">{{ section.headingAction.title }}</span>
							</ShadcnUiSidebarGroupAction>
						</ShortcutTooltip>
						<SidebarTagVisibility
							v-if="section.id === 'tags'"
							:tags="fetchTagTree.data.value ?? []"
							@toggle="handleTagVisibilityToggle"
						/>
						<ShadcnUiSidebarGroupContent>
							<div
								v-if="section.emptyMessage && !section.items.length"
								class="flex h-7 items-center px-2 text-2sm text-sidebar-foreground/60"
							>
								{{ section.emptyMessage }}
							</div>
							<ShadcnUiSidebarMenu v-else>
								<SidebarNestedGroup
									v-model="section.items"
									:item-id="null"
									@create="handleCreate"
									@update-location="section.onUpdateLocation"
								/>
							</ShadcnUiSidebarMenu>
						</ShadcnUiSidebarGroupContent>
					</ShadcnUiSidebarGroup>
				</ShadcnUiSidebarContent>
				<div
					v-if="shownSpotlight"
					:class="
						cn(
							'group/spotlight grid shrink-0 grid-rows-[0fr] border-t border-sidebar-border',
							'transition-[grid-template-rows] duration-200 ease-out motion-reduce:transition-none',
							'data-open:grid-rows-[1fr]',
						)
					"
					:data-open="spotlight ? '' : undefined"
					:inert="!spotlight"
				>
					<div
						:class="
							cn(
								'min-h-0 overflow-hidden opacity-0',
								'transition-opacity duration-200 ease-out motion-reduce:transition-none',
								'group-data-open/spotlight:opacity-100',
							)
						"
					>
						<div class="px-2 pt-2">
							<SidebarSpotlight
								v-if="shownSpotlight === 'star'"
								:title="$t('sidebar.spotlight.star.title')"
								:text="$t('sidebar.spotlight.star.text')"
								:action="{
									label: $t('sidebar.spotlight.star.action'),
									link: config.public.githubRepositoryURL,
									icon: 'mingcute:star-line',
								}"
								@dismiss="closeStarSpotlight"
								@action="closeStarSpotlight"
							/>
							<SidebarSpotlight
								v-else-if="newRelease"
								:title="
									$t('sidebar.spotlight.update.title', {
										latest: newRelease.latestVersion,
									})
								"
								:text="
									$t('sidebar.spotlight.update.text', {
										current: newRelease.currentVersion,
									})
								"
								:action="{
									label: $t('sidebar.spotlight.update.action'),
									link: newRelease.notesUrl,
									icon: 'mingcute:external-link-line',
								}"
								@dismiss="collapseUpdateSpotlight"
							/>
						</div>
					</div>
				</div>
				<ShadcnUiSidebarFooter
					:class="
						cn('shrink-0', !shownSpotlight && 'border-t border-sidebar-border')
					"
				>
					<!--icons are sized in em, so the row text size is what keeps them
						level with the ones in the sections above-->
					<ShadcnUiSidebarMenu class="text-sm">
						<!--the negative margin takes back the menu gap while the row is
							folded, so the gap opens together with the row-->
						<ShadcnUiSidebarMenuItem
							v-if="newRelease"
							:class="
								cn(
									'-mb-1 grid grid-rows-[0fr] opacity-0 *:min-h-0 *:overflow-hidden',
									'transition-[grid-template-rows,opacity] duration-200 ease-out motion-reduce:transition-none',
									'data-open:grid-rows-[1fr] data-open:opacity-100',
								)
							"
							:data-open="newReleaseRowOpen ? '' : undefined"
							:inert="!newReleaseRowOpen"
						>
							<div class="relative">
								<div class="pb-1">
									<ShadcnUiSidebarMenuAction
										side="left"
										disable-direct-interaction
									>
										<Icon name="mingcute:arrow-up-circle-line" />
									</ShadcnUiSidebarMenuAction>
									<!--an inset ring, because the fold clips anything drawn outside
										the row-->
									<ShadcnUiSidebarMenuButton
										size="md"
										class="focus-visible:ring-inset"
										as-child
									>
										<a
											:href="newRelease.notesUrl"
											target="_blank"
											rel="noopener noreferrer"
										>
											<span class="truncate">
												{{ $t("sidebar.spotlight.update.row") }}
											</span>
											<span
												class="ml-auto flex min-w-5.5 items-center justify-center rounded border border-border bg-background px-1.5 py-0.5 text-xs font-medium select-none"
											>
												{{ newRelease.latestVersion }}
											</span>
											<span class="sr-only">
												{{ $t("sidebar.spotlight.new-tab-hint") }}
											</span>
										</a>
									</ShadcnUiSidebarMenuButton>
								</div>
							</div>
						</ShadcnUiSidebarMenuItem>
						<ShadcnUiSidebarMenuItem>
							<ShadcnUiSidebarMenuAction side="left" disable-direct-interaction>
								<Icon name="mingcute:book-6-line" />
							</ShadcnUiSidebarMenuAction>
							<ShadcnUiSidebarMenuButton size="md" as-child>
								<a
									:href="config.public.docsURL"
									target="_blank"
									rel="noopener noreferrer"
								>
									<span class="truncate">
										{{ $t("sidebar.footer.docs") }}
									</span>
									<Icon
										name="mingcute:external-link-line"
										class="ml-auto size-3.5 text-sidebar-foreground/70"
									/>
									<span class="sr-only">
										{{ $t("sidebar.footer.docs-external-link-hint") }}
									</span>
								</a>
							</ShadcnUiSidebarMenuButton>
						</ShadcnUiSidebarMenuItem>
						<ShadcnUiSidebarMenuItem class="@container">
							<ShadcnUiSidebarMenuAction side="left" disable-direct-interaction>
								<Icon name="mingcute:keyboard-line" />
							</ShadcnUiSidebarMenuAction>
							<ShadcnUiSidebarMenuButton
								size="md"
								class="cursor-pointer"
								@click="emit('toggle-shortcuts')"
							>
								<span class="truncate @max-[13.5rem]:hidden">
									{{ $t("sidebar.footer.shortcuts") }}
								</span>
								<span class="hidden truncate @max-[13.5rem]:inline">
									{{ $t("sidebar.footer.shortcuts-narrow") }}
								</span>
								<ShadcnUiKbdGroup class="ml-auto">
									<template
										v-for="(val, index) in extractShortcutKeys(
											shortcutByOS(
												SHORTCUT_ACTIONS.toggleShortcuts.keyboardKey,
												osType,
											),
										)"
										:key="index"
									>
										<ShadcnUiKbd v-if="!val.connector">
											{{ val.key }}
										</ShadcnUiKbd>
										<span
											v-else-if="val.connector === 'sequence'"
											class="text-xs text-muted-foreground"
										>
											{{ $t("shortcuts.connector") }}
										</span>
									</template>
								</ShadcnUiKbdGroup>
							</ShadcnUiSidebarMenuButton>
						</ShadcnUiSidebarMenuItem>
					</ShadcnUiSidebarMenu>
				</ShadcnUiSidebarFooter>
			</div>
		</Transition>
	</ShadcnUiSidebar>
</template>
