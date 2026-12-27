<script lang="ts" setup>
import * as Y from "yjs"
import { HocuspocusProvider } from "@hocuspocus/provider"
import type { Editor } from "@tiptap/core"
import ContentEditor from "./ContentEditor.vue"
import NameEditor from "./NameEditor.vue"
import DiffEditor from "./diff/DiffEditor.vue"
import ActivityTimeline from "./activity-timeline/ActivityTimeline.vue"
import { cn } from "#layers/ui/app/lib/utils"
import { redirectToLogin } from "~/plugins/03.api-fetch"
import { showToastMessage } from "~/components/toast"
import { refreshGapDecorationsInBackground } from "./drag-handle/gap-decorations"
import { editorCaretColors } from "~/assets/css"
import { DOCUMENT_HOOK_QUERY_KEYS } from "~/composables/api/useDocumentHookAPI"
import { asyncRenderBlockUids } from "./blocks/async-render"
import { EDITOR_SCHEMA_VERSION } from "@oxynote/common/schema-version"

interface BranchProviderEntry {
	provider: HocuspocusProvider
	ydoc: Y.Doc
	synced: Ref<boolean>
	readOnly: Ref<boolean>
}

let unsubWsHooksChange: (() => void) | null | undefined = null
// the read-only warning shows once until the connection may write again
let readOnlyWarned = false

// a document the realtime service keeps refusing under a valid session
// gets this many reconnects before the reader is told.
const MAX_REFUSED_RECONNECTS = 3

// turning review off makes the branch list show main as editable about a
// second before main's connection is back and may write again. So the
// read-only warning waits longer than that.
const READ_ONLY_WARNING_DELAY_MS = 5_000

// NOTE: this component is remounted every time the document ID
// is changed (page change)
const props = defineProps<{
	allInitialSectionsLoaded: boolean
	timestamps: DocumentTimestamps
}>()
const emit = defineEmits<{
	(e: "updated-live-icon" | "updated-live-name", val: string): void
	(e: "initial-load-complete" | "fade-in-complete"): void
	(e: "branch-merged", deleted: boolean): void
	(e: "open-settings", target: "github"): void
	(e: "editor-ready" | "name-editor-ready", val: Editor): void
}>()

const config = useRuntimeConfig()
const documentHookAPI = useDocumentHookAPI()
const { t } = useI18n({ useScope: "global" })
const { fetchAuthSession, fetchOrganization, canRoleManage } = useAuthSession()
const editorStore = useEditorStore()
const { useFetchDocumentBranchesByDocId, fetchDocumentTree } = useDocumentAPI()
const { canEditContent } = useActiveDocumentRole()
const fetchBranches = useFetchDocumentBranchesByDocId(
	() => editorStore.activeDocumentId,
)
const { isEditable, isCompactView } = useEditorMeta()
const route = useRoute()
const nuxtApp = useNuxtApp()
const fetchActiveBranchHooks = documentHookAPI.useFetchDocumentHooksByDocID(
	() => editorStore.activeDocumentId,
	() => editorStore.activeBranchId,
)
// the target's hooks load alongside the active ones, like its provider,
// so turning the diff on shows them without waiting on a request
const fetchTargetBranchHooks = documentHookAPI.useFetchDocumentHooksByDocID(
	() => editorStore.activeDocumentId,
	() => editorStore.targetBranchId,
)
const queryCache = useQueryCache()
const wsState = useWebSocketStateStore()
const realtimeSocket = useRealtimeSocketStore()
// every document on the socket is refused at once, and a second read
// would cancel the first. So the refusals that arrive while the session
// is being read share that read.
let sessionRead: ReturnType<typeof fetchAuthSession.refetch> | null = null

const userCaretDetails = computed(() => {
	const caretColors = editorCaretColors()
	const randomIndex = Math.floor(Math.random() * caretColors.length)
	// eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- editorCaretColors always returns a non-empty list, so the random index is in bounds
	const randomColor = caretColors[randomIndex]!

	return {
		name:
			fetchAuthSession.state.value.data?.data?.user.name ||
			t("editor.unknown-user-caret"),
		color: randomColor.value,
	}
})

const activeBranch = computed(() => {
	const branches = fetchBranches.state.value.data
	if (!branches || !editorStore.activeBranchId) {
		return null // still loading branches
	}

	return branches.find((b) => b.branchId === editorStore.activeBranchId) ?? null
})

const branchProviders = shallowReactive(new Map<string, BranchProviderEntry>())
const activeBranchProvider = computed<BranchProviderEntry | null>(() => {
	const bid = editorStore.activeBranchId
	return bid ? (branchProviders.get(bid) ?? null) : null
})
const activeBranchReadOnly = computed(
	() => activeBranchProvider.value?.readOnly.value ?? false,
)
// an owner may edit every document, and an editor may edit this one. So a
// read-only connection is unexpected for them. Anyone else only reads.
const unexpectedReadOnly = computed(
	() =>
		(canRoleManage.value || canEditContent.value) &&
		!!activeBranch.value &&
		!activeBranch.value.protected &&
		activeBranchReadOnly.value,
)
const targetBranchProvider = computed<BranchProviderEntry | null>(() => {
	const bid = editorStore.targetBranchId
	return bid ? (branchProviders.get(bid) ?? null) : null
})

// the reads of the roles that a reconnect started, true once both
// succeeded. It is resolved while there is none.
const roleRead = shallowRef<Promise<boolean>>(Promise.resolve(true))
const nameEditor = ref<Editor | null>(null)
const contentEditor = ref<Editor | null>(null)

// the asynchronously rendered blocks the first editor holds; once every
// one of them has rendered the page height is settled and the fade-in
// cannot shift the content
const initialAsyncBlockUids = ref<string[] | null>(null)
const initialAsyncBlocksRendered = computed(
	() =>
		initialAsyncBlockUids.value?.every((uid) =>
			editorStore.settledBlockRenders.has(uid),
		) ?? false,
)
const readyToReveal = computed(
	() => props.allInitialSectionsLoaded && initialAsyncBlocksRendered.value,
)

import.meta.hot?.accept(() => {
	refreshGapDecorationsInBackground(contentEditor as Ref<Editor | null>)
})

// closing the tab never unmounts anything, so without this the provider is
// only noticed as gone when its socket drops — and until then everyone else
// still sees this user's caret. pagehide is the event that survives a tab
// close; a bfcache eviction (persisted) is skipped, since the page can be
// restored and would come back with dead providers.
useEventListener(window, "pagehide", (event: PageTransitionEvent) => {
	if (event.persisted) {
		return
	}

	destroyBranchProviders()
})

onBeforeUnmount(destroyBranchProviders)

onUnmounted(() => {
	unsubWsHooksChange?.()
})

// the hook menus refetch after their own writes, but a hook the assistant or
// an MCP client adds arrives only on this topic: without it the indicators
// would sit stale until the list expired
watchImmediate(
	() => editorStore.activeDocumentId,
	(newId) => {
		unsubWsHooksChange?.()
		unsubWsHooksChange = null

		if (!newId) {
			return
		}

		unsubWsHooksChange = wsState.state?.subscribe(
			makeWsHooksChangeTopic(newId),
			(rawPayload) => {
				const payload = rawPayload as WSHooksChangePayload

				void queryCache.invalidateQueries({
					key: DOCUMENT_HOOK_QUERY_KEYS.list(newId, payload.branchId),
				})
			},
		)
	},
)

watchImmediate(
	[
		() => editorStore.preloadedBranchIds,
		() => editorStore.activeBranchId,
		() => editorStore.targetBranchId,
	],
	(
		[preloadedBranchIds, activeBranchId, targetBranchId],
		[_1, oldActiveBranchId],
	) => {
		// bound to a local so the guard still narrows inside the callbacks
		// below — a "null-<branchId>" name would open a bogus Y.Doc
		const documentId = editorStore.activeDocumentId
		if (!documentId) {
			return
		}

		// a branch being created is listed under a client id until the
		// server answers. The realtime service has no document for that id,
		// so it refuses the sync.
		preloadedBranchIds.filter(isXid).forEach((branchId) => {
			if (!branchProviders.has(branchId)) {
				const entry = createBranchProvider(
					`${documentId}-${branchId}`,
					activeBranchId === branchId && !oldActiveBranchId, // treat as initial load if this is the active branch
				)
				branchProviders.set(branchId, entry)
			}
		})

		if (activeBranchId && !branchProviders.has(activeBranchId)) {
			const entry = createBranchProvider(
				`${documentId}-${activeBranchId}`,
				oldActiveBranchId ? false : true, // only treat as initial load if there was no previous branch, otherwise it's a branch switch
			)
			branchProviders.set(activeBranchId, entry)
		}

		if (targetBranchId && !branchProviders.has(targetBranchId)) {
			const entry = createBranchProvider(
				`${documentId}-${targetBranchId}`,
				false,
			)
			branchProviders.set(targetBranchId, entry)
		}

		// TODO: old branches need to be cleaned up, but doing that
		// immediately causes issues when switching between branches quickly,
		// as the provider is destroyed before the new one is ready. We
		// should probably add some delay before destroying the old provider,
		// and if the same branch becomes active again during that delay,
		// we cancel the destruction.
		/*
		if (oldActiveBranchId && oldActiveBranchId !== activeBranchId) {
			const entry = branchProviders.get(oldActiveBranchId)
			if (entry) {
				entry.provider.destroy()
				branchProviders.delete(oldActiveBranchId)
			}
		}

		if (oldTargetBranchId && oldTargetBranchId !== targetBranchId) {
			const entry = branchProviders.get(oldTargetBranchId)
			if (entry) {
				entry.provider.destroy()
				branchProviders.delete(oldTargetBranchId)
			}
		}
		*/
	},
)

// the realtime service refuses a deleted branch, and every refusal reconnects
// the socket that the other branches share. So a branch that left the list
// stops syncing, but only after the render has taken its editors down.
watch(
	() => editorStore.preloadedBranchIds,
	(branchIds) => {
		for (const [branchId, entry] of branchProviders) {
			if (
				!branchIds.includes(branchId) &&
				branchId !== editorStore.activeBranchId &&
				branchId !== editorStore.targetBranchId
			) {
				entry.provider.destroy()
				branchProviders.delete(branchId)
			}
		}
	},
	{ flush: "post" },
)

watch(contentEditor, (v) => {
	if (v) {
		emit("editor-ready", v as Editor)
	}
})

watchOnce(initialAsyncBlocksRendered, () => {
	emit("initial-load-complete")
})

if (import.meta.dev) {
	watchImmediate(
		() =>
			initialAsyncBlockUids.value?.filter((uid) =>
				editorStore.settledBlockRenders.has(uid),
			).length,
		(rendered) => {
			const total = initialAsyncBlockUids.value?.length ?? 0

			if (rendered === undefined || total === 0) {
				return
			}

			logAsyncBlockProgress(rendered, total)
		},
	)

	watchOnce(initialAsyncBlocksRendered, () => {
		if (initialAsyncBlockUids.value?.length) {
			logSectionReady("async blocks")
		}
	})

	watchOnce(readyToReveal, () => {
		logSectionReady("all sections")
	})
}

watch(nameEditor, (v) => {
	if (v) {
		emit("name-editor-ready", v as Editor)
	}
})

// a branch that is still loading or unknown is treated as protected, so
// nothing is editable before the branch list has answered
watchImmediate(activeBranch, (branch) => {
	editorStore.setActiveBranchProtected(branch ? branch.protected : true)
})

watchImmediate(
	[() => editorStore.activeBranchId, activeBranchReadOnly],
	([, readOnly]) => {
		editorStore.setActiveBranchReadOnly(readOnly)
	},
)

watch([unexpectedReadOnly, roleRead], async ([readOnly], _, onCleanup) => {
	if (!readOnly) {
		readOnlyWarned = false

		return
	}

	if (readOnlyWarned) {
		return
	}

	// a branch switch or a new role read while the wait below runs starts a
	// second wait. Only the latest one may warn.
	const latest = new AbortController()
	onCleanup(() => {
		latest.abort()
	})

	// a demoted user's connection comes back read-only before the role
	// reads that its reconnect started have answered. So the warning waits
	// for them, and shows only if the user may still edit. A failed read
	// keeps the old role, so it shows no warning. The next reconnect reads
	// again and may warn then.
	const [rolesRead] = await Promise.all([
		roleRead.value,
		delay(READ_ONLY_WARNING_DELAY_MS),
	])
	if (latest.signal.aborted || !rolesRead || !unexpectedReadOnly.value) {
		return
	}

	readOnlyWarned = true
	showToastMessage(
		"warning",
		t("editor.readonly-error.title"),
		t("editor.readonly-error.description"),
		{
			label: t("editor.reload-page"),
			onClick: () => {
				reloadNuxtApp({ force: true })
			},
		},
	)
})

watchImmediate([isEditable, nameEditor, contentEditor], () => {
	if (nameEditor.value) {
		nameEditor.value.setEditable(isEditable.value)
	}

	if (contentEditor.value) {
		contentEditor.value.setEditable(isEditable.value)
	}
})

function destroyBranchProviders(): void {
	for (const [, entry] of branchProviders) {
		entry.provider.destroy()
	}

	branchProviders.clear()
	realtimeSocket.release()
	editorStore.setActiveBranchReadOnly(false)
}

function syncsDocument(ydoc: Y.Doc): boolean {
	for (const [, entry] of branchProviders) {
		if (entry.ydoc === ydoc) {
			return true
		}
	}

	return false
}

function showRealtimeError(): void {
	showToastMessage(
		"error",
		t("editor.realtime-error.title"),
		t("editor.realtime-error.description"),
		{
			label: t("editor.reload-page"),
			onClick: () => {
				reloadNuxtApp({ force: true })
			},
		},
	)
}

function createBranchProvider(
	streamName: string,
	isInitial: boolean,
): BranchProviderEntry {
	const ydoc = new Y.Doc()
	const synced = ref(false)
	const readOnly = ref(false)
	let authenticated = false
	let refusedReconnects = 0

	// a refused document stays unauthenticated on its open connection
	// while the editor stays writable, and what is typed then is lost.
	async function recoverFromRefusal(): Promise<void> {
		// the cached session can be minutes old, and the redirect
		// middleware would send a reader it still holds straight back
		// here. So the session is read again before anything else.
		sessionRead ??= fetchAuthSession.refetch().finally(() => {
			sessionRead = null
		})
		const read = await sessionRead

		// the page or the branch can change while the read runs.
		if (!syncsDocument(ydoc)) {
			return
		}

		const session = read.status === "success" ? read.data : undefined
		if (session && !session.error && !session.data) {
			void redirectToLogin(route.fullPath, true, nuxtApp)

			return
		}

		// the session is valid, so the connection was opened before its
		// cookie arrived, as after a password change on a slow network.
		// A failed read tells nothing, so it gets the same reconnect.
		// The document keeps what was typed meanwhile and syncs it once
		// the service lets it back in.
		if (refusedReconnects < MAX_REFUSED_RECONNECTS) {
			refusedReconnects += 1
			realtimeSocket.reconnect(session?.data?.session.id ?? "")

			return
		}

		showRealtimeError()
	}

	const provider = new HocuspocusProvider({
		websocketProvider: realtimeSocket.socketFor(
			`${config.public.authRealtimeAPIBaseWsURL}?schemaVersion=${EDITOR_SCHEMA_VERSION}`,
			fetchAuthSession.state.value.data?.data?.session.id ?? "",
		),
		name: streamName,
		// a page reopened quickly sends its Auth while the server still sets
		// up the previous provider of the same name. Without its own session
		// key, the new provider gets that provider's close and never syncs.
		sessionAwareness: true,
		document: ydoc,
		token: "notoken",
		onAuthenticated({ scope }) {
			// a role change drops the user's connections, and each one comes
			// back under the new role. So a reconnect reads both roles again.
			if (authenticated) {
				roleRead.value = Promise.all([
					fetchOrganization.refetch(),
					fetchDocumentTree.refetch(),
				]).then((states) => states.every((state) => state.status === "success"))
			}

			authenticated = true
			readOnly.value = scope === "readonly"
		},
		onAuthenticationFailed() {
			void recoverFromRefusal()
		},
		onStateless({ payload }) {
			const data = JSON.parse(payload) as { type?: string }
			if (data.type === "error") {
				console.error(`Error in provider ${streamName}:`, data)
				showRealtimeError()
			}
		},
		onConnect: () => {
			if (isInitial) {
				refreshGapDecorationsInBackground(contentEditor as Ref<Editor | null>)
			}
		},
		// the service authenticates a document before it loads it, and a
		// load that fails refuses the document after all. So only a sync
		// shows that the service let the document back in.
		onSynced: () => {
			refusedReconnects = 0
			synced.value = true
			if (isInitial) {
				if (import.meta.dev) {
					logSectionReady("document data")
				}

				refreshGapDecorationsInBackground(contentEditor as Ref<Editor | null>)
			}
		},
	})

	// a provider on a shared socket joins it only when attached. Destroying
	// the provider detaches it and leaves the socket open.
	provider.attach()

	return { provider, ydoc, synced, readOnly }
}

function updateEditor(editor: Editor) {
	contentEditor.value = editor

	initialAsyncBlockUids.value ??= asyncRenderBlockUids(editor.state.doc)

	// force placeholder decorations to recompute
	contentEditor.value.chain().run()
}

function handleDiffModeChange() {
	// force placeholder decorations to recompute
	contentEditor.value?.chain().run()
}

function showSettings(target: "github") {
	emit("open-settings", target)
}
</script>
<template>
	<div class="flex h-full">
		<!--
		the editors remount when the active branch changes, to avoid issues
		with them not properly updating when the Y.Doc/data provider changes.
		They mount hidden but in layout, so asynchronously rendered blocks
		settle the page height before the fade-in; opacity rather than
		v-show, because gap decorations and charts measure themselves while
		hidden. Pointer events are off until then, or the invisible content
		would answer the pointer with carets and drag handles.
		-->
		<div
			:data-compact-view="isCompactView ? '' : undefined"
			:class="[
				SCROLL_HIGHLIGHT_EDITOR_CLASS,
				'relative flex h-full w-full flex-col items-center transition-opacity duration-300',
				isCompactView && 'mx-auto max-w-320',
				readyToReveal ? 'opacity-100' : 'pointer-events-none opacity-0',
			]"
			@transitionend.self="emit('fade-in-complete')"
		>
			<NameEditor
				v-if="activeBranchProvider?.synced.value"
				:key="`name-${editorStore.activeBranchId}`"
				:active-branch-hooks="fetchActiveBranchHooks.state.value.data || []"
				:target-branch-hooks="fetchTargetBranchHooks.state.value.data || []"
				:timestamps="props.timestamps"
				:active-branch-ydoc="activeBranchProvider.ydoc"
				:active-branch-provider="activeBranchProvider.provider"
				:target-branch-provider="targetBranchProvider?.provider"
				:content-editor="contentEditor as Editor"
				:user-caret-details="userCaretDetails"
				@updated-live-icon="(v) => emit('updated-live-icon', v)"
				@updated-live-name="(v) => emit('updated-live-name', v)"
				@editor-ready="(v) => (nameEditor = v)"
				@branch-merged="(deleted) => emit('branch-merged', deleted)"
				@open-settings="(target: 'github') => showSettings(target)"
			/>
			<!--
			the content and the activity timeline share one grid cell, so they
			crossfade in place
			-->
			<div
				class="grid w-full min-w-0 flex-1 grid-cols-[minmax(0,1fr)] justify-items-center"
			>
				<!--
				the hidden editor keeps its width, because its blocks measure
				themselves while the activity timeline is open. It is cut to the
				timeline's height, so it does not make the page longer
				-->
				<div
					v-if="activeBranchProvider?.synced.value"
					:key="`content-${editorStore.activeBranchId}`"
					:class="
						cn(
							'flex w-full min-w-0 flex-col transition-[opacity,visibility] duration-300 [grid-area:1/1]',
							editorStore.activityTimelineActive
								? 'pointer-events-none invisible h-0 min-h-full overflow-y-clip opacity-0'
								: 'opacity-100',
						)
					"
				>
					<ContentEditor
						v-show="!editorStore.reviewableDiffActive"
						:active-branch-provider="activeBranchProvider.provider"
						:active-branch-ydoc="activeBranchProvider.ydoc"
						:active-branch-hooks="fetchActiveBranchHooks.state.value.data || []"
						:name-editor="nameEditor as Editor"
						:user-caret-details="userCaretDetails"
						@editor-ready="(v) => updateEditor(v)"
						@open-settings="(target: 'github') => showSettings(target)"
					/>
					<DiffEditor
						v-if="
							editorStore.reviewableDiffActive &&
							targetBranchProvider &&
							activeBranchProvider !== targetBranchProvider &&
							contentEditor
						"
						:target-branch-ydoc="targetBranchProvider.ydoc"
						:active-branch-ydoc="activeBranchProvider.ydoc"
						:active-branch-hooks="fetchActiveBranchHooks.state.value.data || []"
						:target-branch-hooks="fetchTargetBranchHooks.state.value.data || []"
						:content-editor="contentEditor as Editor"
						@diff-mode-changed="handleDiffModeChange"
					/>
				</div>
				<Transition v-bind="defaultTransitionProps">
					<ActivityTimeline
						v-show="editorStore.activityTimelineActive"
						class="self-start [grid-area:1/1]"
					/>
				</Transition>
			</div>
		</div>
	</div>
</template>
