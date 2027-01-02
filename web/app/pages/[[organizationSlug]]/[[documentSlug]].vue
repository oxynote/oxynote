<script lang="ts" setup>
import {
	documentTreeBreadcrumbs,
	documentTreePath,
	extractDocumentTreeElement,
} from "~/components/sidebar"
import {
	redirectToDocId,
	redirectToFirst,
	redirectToLogin,
	redirectToOrgRoot,
} from "~/plugins/03.api-fetch"
import { showRequestErrorToast, showToastMessage } from "~/components/toast"
import type { Editor } from "@tiptap/core"

const DOC_CREATION_MIN_SPINNER_TIME_MS = 500
const ACTIVITY_TIMELINE_VIEW = "activity" // ?view= of an open activity timeline

definePageMeta({
	name: "document-editor",
	key(route) {
		// prevent page reload on slug (org name or doc name) change
		return route.name as string
	},
	middleware: async (to) => {
		const nuxtApp = useNuxtApp()
		const { fetchDocumentTree } = useDocumentAPI()
		const { fetchOrganization } = useAuthSession()
		const orgRealName = (await fetchOrganization.refresh()).data?.data?.slug

		if (!orgRealName) {
			return redirectToLogin(to.fullPath, true, nuxtApp)
		}

		// resolved before the page renders so capability-gated markup is
		// already correct server-side and nothing appears then vanishes on
		// hydration. Instantiated through runWithContext because the vue app
		// context is gone after an await, and the query injects its option
		// defaults
		await nuxtApp.runWithContext(() =>
			useCapabilitiesAPI().fetchCapabilities.refresh(),
		)

		if (!to.params.documentSlug || typeof to.params.documentSlug !== "string") {
			const docTree = await fetchDocumentTree.refresh()
			if (!docTree.data?.length) {
				// if no documents exist, just return and show the "no document" view
				return
			}

			return await redirectToFirst(
				orgRealName,
				fetchOrganization,
				fetchDocumentTree,
				null,
			)
		}

		// the slug can be either name-id or id
		const docSlugInfo = extractDocInfoFromSlug(to.params.documentSlug)
		if (!docSlugInfo) {
			return await redirectToFirst(
				orgRealName,
				fetchOrganization,
				fetchDocumentTree,
				null,
			)
		}

		const orgSlugName = to.params.organizationSlug as string | undefined
		const docTree = await fetchDocumentTree.refresh()
		const docSlugName = docSlugInfo.name
		const docRealName = docNameByIdInDocumentTree(
			docTree.data ?? [],
			docSlugInfo.id,
		)

		// null means the document doesn't exist in the tree
		if (docRealName === null) {
			return await redirectToFirst(
				orgRealName,
				fetchOrganization,
				fetchDocumentTree,
				null,
			)
		}

		if (
			!orgSlugName ||
			!equalNameSlugs(orgSlugName, orgRealName) ||
			(docRealName &&
				(!docSlugName || !equalNameSlugs(docSlugName, docRealName)))
		) {
			return navigateTo(
				{
					path: `/${createNameSlug(orgRealName)}/${createNameSlugWithId(
						docRealName,
						docSlugInfo.id,
					)}`,
					query: to.query,
					hash: to.hash,
				},
				{
					replace: true,
				},
			)
		}
	},
})

useShortcut() // use for side effects
const pageRoute = useRoute()
const pageRouter = useRouter()
const {
	fetchDocumentTree,
	updateDocumentTreeElementCache,
	createDocument,
	deleteDocument,
	duplicateDocument,
	useFetchDocumentBranchesByDocId,
	recordBranchView,
} = useDocumentAPI()
const { deleteTag, updateTagTreeDocumentCache } = useTagAPI()
const { fetchOrganization } = useAuthSession()
const { t } = useI18n({ useScope: "global" })
const { isAssistantEnabled } = useCapabilitiesAPI()
const wsState = useWebSocketStateStore()
const sidebarOpen = useSidebarOpenState()
let unsubWsDocMetadataChange: (() => void) | null | undefined = null

// we use this to track whether all sections have loaded their initial data
// (only applies to data that is loaded immediately after page load)
const loadedSections = ref({
	sidebar: false,
	documentMetadata: false,
	documentEditor: false,
})
const allSectionsLoaded = computed(() =>
	Object.values(loadedSections.value).every((v) => v),
)

const createLoading = ref(false)
const settingModalOpen = ref<
	boolean | "org-members" | "github" | "data-sources"
>(false)
const searchModalOpen = ref(false)
const shortcutsModalOpen = ref(false)
const importModalOpen = ref(false)
const pendingDocDeletion = ref<{
	deleteDocument: () => Promise<void>
	name: string
} | null>(null)
const pendingTagDeletion = ref<{
	deleteTag: () => Promise<void>
	name: string
} | null>(null)
const notificationSidebarOpen = ref(false)
const variableSidebarOpen = ref(false)
const variableEditing = ref(false)
// the url hash that links a block. Every replace of the url takes its hash
// from here, because the route still holds a dropped hash until the
// replace that dropped it lands
const linkedBlockHash = ref(pageRoute.hash)
const contentEditorRef = shallowRef<Editor | null>(null)
const nameEditorRef = shallowRef<Editor | null>(null)
const { usedVariableIds, totalCount: variableCount } =
	useVariableUsage(contentEditorRef)
const editorStore = useEditorStore()
const mainArea = useTemplateRef("main")
const { width: mainAreaWidth } = useElementSize(mainArea)
watchImmediate(mainAreaWidth, editorStore.updateMainAreaWidth)
const pageReady = usePageReady()
// the document the url names, read from the url alone. The tree may
// no longer hold it.
const urlDocId = computed(() => {
	const slug = pageRoute.params.documentSlug
	if (typeof slug !== "string") {
		return null
	}

	return extractDocInfoFromSlug(slug)?.id ?? null
})
const activeDocMetadata = computed(() => {
	if (!urlDocId.value) {
		return null
	}

	const elem = extractDocumentTreeElement(
		fetchDocumentTree.data.value ?? [],
		urlDocId.value,
	)
	if (!elem) {
		return null
	}

	return {
		id: elem.id,
		name: elem.documentName,
		icon: elem.icon,
		protected: elem.protected,
	}
})
const fetchBranches = useFetchDocumentBranchesByDocId(
	() => activeDocMetadata.value?.id,
)
const timestamps = ref<DocumentTimestamps>({})
const breadcrumbs = computed(() => {
	// this data should be already synced by this point (in the page meta or
	// other places like the sidebar)
	if (!fetchDocumentTree.data.value || !activeDocMetadata.value) {
		return []
	}

	return documentTreeBreadcrumbs(
		fetchDocumentTree.data.value,
		activeDocMetadata.value.id,
	)
})

let recordedBranchView = ""

useHead({
	title: () =>
		activeDocMetadata.value
			? t("general.document-page-title", {
					suffix: activeDocMetadata.value.name,
				})
			: t("general.default-page-title"),
})

onUnmounted(() => {
	unsubWsDocMetadataChange?.()
})

watch(fetchDocumentTree.state, (newV) => {
	if (!urlDocId.value) {
		return
	}

	// handle the case where the current document got deleted or the user lost
	// access to it, by redirecting to the first available document. A hidden
	// document stays in the tree while a document below it can be opened.
	const elem = extractDocumentTreeElement(newV.data ?? [], urlDocId.value)
	if (!elem || isDocumentRestricted(elem)) {
		void redirectToFirst(null, fetchOrganization, fetchDocumentTree, null)
	}
})

watchImmediate(
	() => activeDocMetadata.value?.id,
	(newV) => {
		editorStore.updateActiveDocumentId(newV ?? null)
		applyUrlView()
		pageReady.value = false

		if (import.meta.dev) {
			// NOCOV: dev-only load timing; tests run a production build.
			startLoadProgress()
		}
	},
)

watch(() => pageRoute.query.view, applyUrlView)

watchImmediate(
	[
		() => activeDocMetadata.value?.id,
		() => editorStore.activeBranchId,
		() => fetchBranches.data.value,
	],
	([docId, branchId, branches]) => {
		if (
			!docId ||
			!branchId ||
			!branches?.some((b) => b.branchId === branchId)
		) {
			return
		}

		const key = `${docId}-${branchId}`
		if (key === recordedBranchView) {
			return
		}

		recordedBranchView = key

		void recordBranchView
			.mutateAsync({ docId: docId, branchId: branchId })
			.catch((err: unknown) => {
				console.error("Failed to record branch view:", err)
			})
	},
)

if (import.meta.dev) {
	// NOCOV: dev-only load timing; tests run a production build.
	watchOnce(
		() => loadedSections.value.sidebar,
		() => {
			logSectionReady("sidebar")
		},
	)

	watchOnce(
		() => loadedSections.value.documentMetadata,
		() => {
			logSectionReady("header")
		},
	)
}

// a document url opens the branch its ?branch=<id> names, or the default
// branch when it names none the document has. This runs only when the
// query changes or the branch list loads for the first time. A refetch
// of the list is skipped. The header switches the branch before the url
// is updated, so a refetch in between would read the old branch from
// the url and switch back to it
watchImmediate(
	[() => pageRoute.query.branch, fetchBranches.state],
	([queryBranch, branchState], [oldQueryBranch, oldBranchState]) => {
		const branches = branchState.data

		if (!branches?.length) {
			return
		}

		if (queryBranch === oldQueryBranch && oldBranchState?.data?.length) {
			return
		}

		const defaultBranch = branches.find((b) => b.default)
		const branch =
			branches.find((b) => b.branchId === queryBranch) ?? defaultBranch

		// a query naming no branch of the document is rewritten here. The
		// watcher below only runs when the branch changes
		if (!branch || branch.branchId === editorStore.activeBranchId) {
			syncDocumentQuery()
			return
		}

		editorStore.updateActiveBranchId(branch.branchId)
		editorStore.updateTargetBranchId(
			branch.default ? null : (defaultBranch?.branchId ?? null),
		)
	},
)

watchImmediate(
	[
		fetchBranches.state,
		() => editorStore.activeBranchId,
		() => editorStore.targetBranchId,
		() => editorStore.mappedDefaultBranchId,
	],
	([branchState]) => {
		if (!activeDocMetadata.value?.id || !branchState.data?.length) {
			return
		}

		const branches = branchState.data

		// NOTE: for now we preload all branches of the document as soon as
		// we have them, to avoid loading states when switching between
		// branches. In the future, we might want to have a more on-demand
		// loading strategy
		editorStore.updatePreloadedBranchIds(branches.map((b) => b.branchId))

		const activeBranch = branches.find(
			(b) => b.branchId === editorStore.activeBranchId,
		)
		const targetBranch = branches.find(
			(b) => b.branchId === editorStore.targetBranchId,
		)
		const mappedDefaultBranch = branches.find(
			(b) => b.branchId === editorStore.mappedDefaultBranchId,
		)
		const defaultBranch = branches.find((b) => b.default)

		if (!activeBranch) {
			editorStore.updateActiveBranchId(defaultBranch?.branchId ?? null)
		}

		if (
			!targetBranch ||
			editorStore.targetBranchId === editorStore.activeBranchId
		) {
			if (editorStore.activeBranchId !== defaultBranch?.branchId) {
				editorStore.updateTargetBranchId(defaultBranch?.branchId ?? null)
			} else {
				editorStore.updateTargetBranchId(null)
			}
		}

		if (!mappedDefaultBranch) {
			editorStore.updateMappedDefaultBranchId(defaultBranch?.branchId ?? null)
		}

		// NOTE: for now, reviewable actions are available only when there are
		// multiple branches and the active branch is not the default branch. In
		// the future, we might want to have more granular control over this
		// (e.g. allow reviewable actions on the default branch, or have a
		// separate setting to enable/disable reviewable actions regardless of
		// the number of branches)
		editorStore.setBranchReviewableActionsActive(
			branches.length > 1 && !activeBranch?.default,
		)
	},
)

// the address bar names the active branch, so a copied url opens it. A
// switch from one branch to another also drops the linked block, which
// belongs to the branch being left
watchImmediate(
	() => editorStore.activeBranchId,
	(_branchId, oldBranchId) => {
		syncDocumentQuery(!!oldBranchId)
	},
)

// the address bar also names the open activity timeline. Opening it drops
// the linked block, which belongs to the content
watch(
	() => editorStore.activityTimelineActive,
	(active) => {
		syncDocumentQuery(active)
	},
)

// sync, so the hash is already current when a watcher above rewrites the
// url in the same flush. A navigation to ?branch=<default>#<block> would
// otherwise be rewritten with the hash of the route before it
watch(
	() => pageRoute.hash,
	(hash) => {
		linkedBlockHash.value = hash

		// the linked block is part of the content
		if (hash) {
			editorStore.setActivityTimelineActive(false)
		}
	},
	{ flush: "sync" },
)

// NOCOV: the server-side render skips this; tests run the client bundle.
if (import.meta.client) {
	watchImmediate(
		() => activeDocMetadata.value?.id,
		(newId) => {
			if (!loadedSections.value.documentMetadata) {
				loadedSections.value.documentMetadata = true
			}

			unsubWsDocMetadataChange?.()
			if (!newId) {
				return
			}

			unsubWsDocMetadataChange = wsState.state?.subscribe(
				makeWsDocumentMetadataChangeTopic(newId),
				(rawPayload) => {
					const payload = rawPayload as WSDocumentMetadataPayload

					updateDocumentTreeBranchProtected(payload.branchId, payload.protected)

					// turning review on or off always changes main's protection.
					// So an unknown branch or a new protection means the list is
					// stale.
					const branches = fetchBranches.state.value.data
					const branch = branches?.find((b) => b.branchId === payload.branchId)

					if (branches && branch?.protected !== payload.protected) {
						void fetchBranches.refetch()
					}

					const branchTimestamp: DocumentTimestamps[string] = {
						created: {
							at: new Date(payload.createdAt),
							user: null,
						},
						updated: {
							at: new Date(payload.updatedAt ?? payload.createdAt),
							user: null,
						},
					}

					if (payload.createdBy) {
						const member = fetchOrganization.data.value?.data?.members.find(
							(m) => m.user.id === payload.createdBy,
						)

						if (member) {
							branchTimestamp.created.user = {
								id: member.user.id,
								name: member.user.name,
							}
						}
					}

					if (payload.lastUpdatedBy) {
						const member = fetchOrganization.data.value?.data?.members.find(
							(m) => m.user.id === payload.lastUpdatedBy,
						)

						if (member) {
							branchTimestamp.updated.user = {
								id: member.user.id,
								name: member.user.name,
							}
						}
					}

					timestamps.value = {
						...timestamps.value,
						[payload.branchId]: branchTimestamp,
					}
				},
			)
		},
	)
}

// the inbox and the variables panel share one place, so opening one
// closes the other. The variables panel stays open while it is in edit
// mode, and the inbox waits until it leaves it.
function toggleNotificationSidebar() {
	if (!notificationSidebarOpen.value && variableEditing.value) {
		showToastMessage(
			"warning",
			t("variable.editing-toast.title"),
			t("variable.editing-toast.description"),
		)
		return
	}

	notificationSidebarOpen.value = !notificationSidebarOpen.value
	if (notificationSidebarOpen.value) {
		variableSidebarOpen.value = false
	}
}

function toggleVariableSidebar() {
	setVariableSidebarOpen(!variableSidebarOpen.value)
}

function setVariableSidebarOpen(open: boolean) {
	if (!open && variableEditing.value) {
		return
	}

	variableSidebarOpen.value = open
	if (open) {
		notificationSidebarOpen.value = false
	}
}

// a document url opens the activity timeline when its ?view= names it. A
// linked block is part of the content, so its url opens the editor
function applyUrlView() {
	editorStore.setActivityTimelineActive(
		pageRoute.query.view === ACTIVITY_TIMELINE_VIEW && !pageRoute.hash,
	)
}

// the query of this page's url, naming the active branch and view.
// The default branch is left unnamed, unless the url already names it.
// Every replace of the url must take
// its query from here. A replace with the route's old query would cancel
// one that was started in the same tick
function documentQuery() {
	const activeBranch = fetchBranches.state.value.data?.find(
		(b) => b.branchId === editorStore.activeBranchId,
	)
	let branch = pageRoute.query.branch
	if (activeBranch && branch !== activeBranch.branchId) {
		branch = activeBranch.default ? undefined : activeBranch.branchId
	}

	return {
		...pageRoute.query,
		branch: branch,
		view: editorStore.activityTimelineActive
			? ACTIVITY_TIMELINE_VIEW
			: undefined,
	}
}

function replaceDocumentUrl() {
	void pageRouter.replace({
		path: pageRoute.path,
		query: documentQuery(),
		hash: linkedBlockHash.value,
	})
}

function syncDocumentQuery(shouldDropLinkedBlock = false) {
	// signing out resets the store. A replace would cancel the redirect
	if (!editorStore.activeDocumentId) {
		return
	}

	const query = documentQuery()
	if (
		query.branch === pageRoute.query.branch &&
		query.view === pageRoute.query.view
	) {
		return
	}

	if (shouldDropLinkedBlock) {
		dropLinkedBlock()
	}

	replaceDocumentUrl()
}

function applyDocumentNameChange(name: string) {
	if (!activeDocMetadata.value) {
		// NOCOV: the container that sends this renders only with a document.
		return
	}

	if (!name) {
		name = t("editor.new-document-name")
	}

	updateDocumentTreeElementCache(activeDocMetadata.value.id, {
		name: name,
		icon: activeDocMetadata.value.icon,
		protected: activeDocMetadata.value.protected,
	})
	updateTagTreeDocumentCache(activeDocMetadata.value.id, {
		name: name,
		icon: activeDocMetadata.value.icon,
		protected: activeDocMetadata.value.protected,
	})

	void pageRouter.replace({
		path: `/${createNameSlug(fetchOrganization.data.value?.data?.slug || "")}/${createNameSlugWithId(
			name,
			activeDocMetadata.value.id,
		)}`,
		query: documentQuery(),
		hash: linkedBlockHash.value,
	})
}

function refreshOrganizationRouteSlug() {
	if (!activeDocMetadata.value) {
		return
	}

	void pageRouter.replace({
		path: `/${createNameSlug(fetchOrganization.data.value?.data?.slug || "")}/${createNameSlugWithId(
			activeDocMetadata.value.name,
			activeDocMetadata.value.id,
		)}`,
		query: documentQuery(),
		hash: linkedBlockHash.value,
	})
}

function applyIconChange(icon: string) {
	if (!activeDocMetadata.value) {
		// NOCOV: the container that sends this renders only with a document.
		return
	}

	updateDocumentTreeElementCache(activeDocMetadata.value.id, {
		name: activeDocMetadata.value.name,
		icon: icon,
		protected: activeDocMetadata.value.protected,
	})
	updateTagTreeDocumentCache(activeDocMetadata.value.id, {
		name: activeDocMetadata.value.name,
		icon: icon,
		protected: activeDocMetadata.value.protected,
	})
}

async function handleDocumentCreation(
	parentId: string | null,
	skipOptimistic = false,
) {
	pendingDocDeletion.value = null
	createLoading.value = true

	try {
		await Promise.all([
			createDocument.mutateAsync({
				name: t("editor.new-document-name"),
				icon: "mingcute:document-2-fill",
				parentId: parentId,
				skipLocalOptimisticInsert: skipOptimistic,
			}),
			delay(DOC_CREATION_MIN_SPINNER_TIME_MS), // slight delay to prevent spinner flicker
		])

		if (fetchDocumentTree.state.value.data?.length === 1) {
			await until(fetchDocumentTree.isLoading).toBe(false)
			await redirectToFirst(null, fetchOrganization, fetchDocumentTree, null)
		}
	} catch (err) {
		showRequestErrorToast(err, t("sidebar.errors.create-document-failed"))
		return
	} finally {
		createLoading.value = false
	}
}

// null/undefined deletes the active document.
function handleDocumentDeletion(id: string | null | undefined) {
	id = id ?? activeDocMetadata.value?.id
	if (!id) {
		return
	}

	const name = extractDocumentTreeElement(
		fetchDocumentTree.data.value ?? [],
		id,
	)?.documentName
	if (!name) {
		return
	}

	// the open document stays in the tree until the server deletes it, so a
	// refused deletion keeps it open. Once it is gone, the tree watcher
	// moves to another document.
	const holdsOpenDocument = documentTreePath(
		fetchDocumentTree.data.value ?? [],
		urlDocId.value ?? "",
	).some((elem) => elem.id === id)

	pendingDocDeletion.value = {
		name: name,
		deleteDocument: async () => {
			try {
				await deleteDocument.mutateAsync({
					id: id,
					skipOptimisticRemoval: holdsOpenDocument,
				})

				if (!fetchDocumentTree.data.value?.length) {
					await redirectToOrgRoot(fetchOrganization)
				}

				showToastMessage(
					"success",
					t("editor.document-deletion-modal.deletion-success", { name }),
				)
			} catch (err) {
				showRequestErrorToast(err, t("editor.errors.deletion-failed"))
			}
		},
	}
}

function handleTagDeletion(tag: { id: string; name: string }) {
	pendingTagDeletion.value = {
		name: tag.name,
		deleteTag: async () => {
			try {
				await deleteTag.mutateAsync(tag.id)
			} catch (err) {
				showRequestErrorToast(err, t("sidebar.errors.delete-tag-failed"))
			}
		},
	}
}

async function handleDocumentDuplication(id?: string) {
	if (!id) {
		id = activeDocMetadata.value?.id
	}

	if (!id) {
		return
	}

	// the copy lands beside the document, so it needs an editor of the parent
	const parent = documentTreePath(fetchDocumentTree.data.value ?? [], id).at(-2)
	if (parent && !documentPermissions(parent.role).canAddChildDocument) {
		showToastMessage(
			"error",
			t("general.errors.role-not-allowed"),
			t("general.errors.page-duplicate-not-allowed-description"),
		)
		return
	}

	createLoading.value = true

	try {
		const doc = await duplicateDocument.mutateAsync(id)
		if (doc) {
			await redirectToDocId(doc.id, fetchOrganization)
		}
	} catch (err) {
		showRequestErrorToast(err, t("editor.errors.duplication-failed"))
	} finally {
		createLoading.value = false
	}
}

function updateDocumentTreeBranchProtected(
	branchId: string,
	protectedMode: boolean,
) {
	if (!activeDocMetadata.value) {
		// NOCOV: the page listens for changes only while a document is open.
		return
	}

	// document tree elements contain the protected status of the default
	// branch
	if (editorStore.mappedDefaultBranchId !== branchId) {
		return
	}

	if (activeDocMetadata.value.protected === protectedMode) {
		return
	}

	updateDocumentTreeElementCache(activeDocMetadata.value.id, {
		name: activeDocMetadata.value.name,
		icon: activeDocMetadata.value.icon,
		protected: protectedMode,
	})
}

function handleBranchMerge() {
	// NOTE: for now this assumes that there are 2 branches but this will change
	// in the future
	if (!editorStore.mappedDefaultBranchId) {
		return
	}

	editorStore.updateActiveBranchId(editorStore.mappedDefaultBranchId)
	editorStore.updateTargetBranchId(null)
}

function dropLinkedBlock() {
	clearTiptapScrollElementHighlightOverlays()
	linkedBlockHash.value = ""
}

function clearLinkedBlock() {
	if (!linkedBlockHash.value) {
		return
	}

	dropLinkedBlock()
	replaceDocumentUrl()
}
</script>
<template>
	<ShadcnUiSidebarProvider v-model:open="sidebarOpen">
		<ShadcnUiTooltipProvider>
			<AppSidebar
				:all-initial-sections-loaded="allSectionsLoaded"
				:notification-sidebar-open="notificationSidebarOpen"
				:variable-sidebar-open="variableSidebarOpen"
				:variable-editing="variableEditing"
				:variable-usage="{
					usedOnCurrentPage: usedVariableIds.size,
					total: variableCount,
				}"
				@create-document="handleDocumentCreation"
				@duplicate-document="handleDocumentDuplication"
				@delete-document="handleDocumentDeletion"
				@delete-tag="handleTagDeletion"
				@open-settings="(target) => (settingModalOpen = target)"
				@toggle-search="searchModalOpen = !searchModalOpen"
				@toggle-settings="settingModalOpen = !settingModalOpen"
				@toggle-shortcuts="shortcutsModalOpen = !shortcutsModalOpen"
				@open-import="importModalOpen = true"
				@toggle-notifications="toggleNotificationSidebar"
				@toggle-variables="toggleVariableSidebar"
				@initial-load-complete="loadedSections.sidebar = true"
			/>
			<ExtraContextSidebar
				v-model="notificationSidebarOpen"
				:title="t('sidebar.notification-sheet.title')"
				:description="t('sidebar.notification-sheet.description')"
			>
				<template #default="{ close }">
					<NotificationBox @close-notification-box="close" />
				</template>
			</ExtraContextSidebar>
			<ExtraContextSidebar
				:model-value="variableSidebarOpen"
				:title="t('variable.title')"
				:description="t('variable.sheet-description')"
				@update:model-value="setVariableSidebarOpen"
			>
				<template #default="{ close }">
					<VariablesPanel
						v-model:editing="variableEditing"
						class="h-full"
						:used-variable-ids="usedVariableIds"
						@close-variable-panel="close"
					/>
				</template>
			</ExtraContextSidebar>
			<SettingsBaseModal
				v-model="settingModalOpen"
				@refresh-organization-slug="refreshOrganizationRouteSlug"
			/>
			<SearchModal v-model="searchModalOpen" />
			<ShortcutModal v-model="shortcutsModalOpen" />
			<EditorBlocksMetricsConfigModalBaseModal
				@open-settings="() => (settingModalOpen = 'data-sources')"
			/>
			<EditorBlocksLogsConfigModalBaseModal
				@open-settings="() => (settingModalOpen = 'data-sources')"
			/>
			<DocumentDeletionModal v-model="pendingDocDeletion" />
			<TagDeletionModal v-model="pendingTagDeletion" />
			<DocumentImportModal
				v-model="importModalOpen"
				@open-document="(id) => redirectToDocId(id, fetchOrganization)"
			/>
			<main ref="main" class="w-full min-w-0 bg-background">
				<EditorIconPickerProvider>
					<DocumentHeader
						:all-initial-sections-loaded="allSectionsLoaded"
						:breadcrumbs="breadcrumbs"
						:timestamps="timestamps"
						@delete-document="handleDocumentDeletion(null)"
						@duplicate-document="handleDocumentDuplication"
					/>
					<div class="relative h-auto">
						<Transition
							v-bind="
								defaultTransitionProps /*this transition is needed when switching between no document and document editor*/
							"
						>
							<EditorNoDocumentIndicator
								v-if="!activeDocMetadata"
								:all-sections-loaded="allSectionsLoaded"
								:create-loading="createLoading"
								class="absolute top-0 left-0 w-full"
								@create-document="() => handleDocumentCreation(null, true)"
								@load-complete="loadedSections.documentEditor = true"
							/>
							<div v-else>
								<!--a wrapper is needed to prevent transitions on :key change-->
								<EditorDocumentContainer
									:key="activeDocMetadata.id"
									:all-initial-sections-loaded="allSectionsLoaded"
									:timestamps="timestamps"
									@click="clearLinkedBlock"
									@dragstart="clearLinkedBlock"
									@keydown="clearLinkedBlock"
									@updated-live-name="applyDocumentNameChange"
									@updated-live-icon="applyIconChange"
									@branch-merged="handleBranchMerge"
									@initial-load-complete="loadedSections.documentEditor = true"
									@fade-in-complete="pageReady = true"
									@open-settings="
										(target: 'github') => (settingModalOpen = target)
									"
									@editor-ready="(v: Editor) => (contentEditorRef = v)"
									@name-editor-ready="(v: Editor) => (nameEditorRef = v)"
								/>
							</div>
						</Transition>
					</div>
				</EditorIconPickerProvider>
			</main>
			<AIChatSidebar v-if="isAssistantEnabled" />
		</ShadcnUiTooltipProvider>
	</ShadcnUiSidebarProvider>
</template>
