<script lang="ts" setup>
import { highlightOverlayByNodeType } from "./config"
import { DragHandle } from "./MainElement"
import type { Editor } from "@tiptap/vue-3"
import type { Node } from "@tiptap/pm/model"
import type { HocuspocusProvider } from "@hocuspocus/provider"
import { cn } from "#layers/ui/app/lib/utils"
import HookMenuContent from "../hooks/HookMenuContent.vue"
import { HOOK_ICON_STATUS_CLASS, hookGroupStatus } from "../hooks/hook-status"
import CoreMenu from "./menu-options/CoreMenu.vue"
import { useHighlightOverlay } from "../highlight-overlay"

// duration to wait before unlocking drag handle after menu closes,
// allowing the close animation to complete without visual flicker
const MENU_CLOSE_ANIMATION_DURATION = 150

const props = defineProps<{
	editor: Editor
	activeBranchHooks?: DocumentHook[]
	// given only where the diff can be shown
	targetBranchHooks?: DocumentHook[]
	dataSyncProvider?: HocuspocusProvider | null
}>()
const emit = defineEmits<{
	(
		e: "add-node-comment" | "open-node-comment" | "delete-node-comment",
		pos: number,
	): void
	(e: "open-settings", target: "github"): void
	// the uid of the block the handle shows on, null once it hides
	(e: "hovered-block-change", blockId: string | null): void
}>()

const { isLocked, updateLock, isReadOnlyOrDiff } = useEditorMeta()
const { isScrolling } = useWindowScroll()
const isMinWidth1024px = useMediaQuery("(min-width: 1024px)")
// a screen that cannot hover hides the handle, hook button included, so
// the block menu carries the hook options there at any width
const cannotHover = useMediaQuery("(hover: none)")

const {
	show: showHighlight,
	hide: hideHighlight,
	isShown: isHighlightShown,
} = useHighlightOverlay()
const nodeActionMenuOpen = ref(false)
const hookMenuOpen = ref(false)
const hoveringDrag = ref(false)

const processedActiveBranchHooks = computed(() => {
	return props.activeBranchHooks ?? []
})
const hoveredNodePos = ref<number | null>(null)
let hoveredNodeUid: string | null = null
const hoveredMetadata = computed(() => {
	if (hoveredNodePos.value == null) {
		return null
	}

	const node = props.editor.state.doc.nodeAt(hoveredNodePos.value)
	if (!node) {
		return null
	}

	const nodeId = node.attrs.uid as string
	const hooks = processedActiveBranchHooks.value.filter((h) => {
		return h.blockId === nodeId
	})

	return {
		node: node,
		nodePos: hoveredNodePos.value,
		nodeId: nodeId,
		nodeHooks: hooks.length ? hooks : null,
		nodeHookStatus: hookGroupStatus(hooks),
	}
})
const compactHandles = computed(() => {
	return !isMinWidth1024px.value
})

// the lock outlives this component, so a menu still open here would leave
// the next editor locked.
onUnmounted(() => {
	updateLock(false)
	removeDragOverlay()
})

watch([nodeActionMenuOpen, hookMenuOpen], ([nodeOpen, hookOpen]) => {
	const anyOpen = nodeOpen || hookOpen

	if (anyOpen) {
		updateLock(true)

		const nodeEl = getCurrentNodeEl()
		if (nodeEl) {
			createDragOverlay(nodeEl)
		}
	} else {
		// delay unlock to let close animation complete without visual flicker
		setTimeout(() => {
			// only unlock if no menu has reopened in the meantime
			if (!nodeActionMenuOpen.value && !hookMenuOpen.value) {
				updateLock(false)
			}
		}, MENU_CLOSE_ANIMATION_DURATION)
	}

	if (!hoveringDrag.value && !anyOpen) {
		removeDragOverlay()
	}
})
whenever(isScrolling, () => {
	// the highlight of an open menu follows its block
	if (nodeActionMenuOpen.value || hookMenuOpen.value) {
		return
	}

	removeDragOverlay()
})
watch(
	() => hoveredMetadata.value?.nodeId ?? null,
	(blockId) => {
		emit("hovered-block-change", blockId)
	},
)

function handleNodeHover(data: { pos: number; node: Node | null }) {
	const uid = (data.node?.attrs.uid as string | null | undefined) ?? null
	const sameNode = uid !== null && uid === hoveredNodeUid
	hoveredNodeUid = uid
	hoveredNodePos.value = data.node ? data.pos : null

	if (!data.node) {
		removeDragOverlay()
		return
	}

	// the highlight of an open menu follows its block in handleNodeMove
	if (nodeActionMenuOpen.value || hookMenuOpen.value) {
		return
	}

	// an edit above gives the same block a new position, so only another
	// block ends the highlight
	if (!sameNode) {
		removeDragOverlay()
	} else if (isHighlightShown()) {
		highlightHeldNode()
	}
}

function handleNodeMove() {
	if (!nodeActionMenuOpen.value && !hookMenuOpen.value) {
		return
	}

	const nodeElem = getCurrentNodeEl()
	if (nodeElem) {
		createDragOverlay(nodeElem)
	}
}

function getCurrentNodeEl(): HTMLElement | null {
	if (hoveredNodePos.value == null) {
		return null
	}

	return props.editor.view.nodeDOM(hoveredNodePos.value) as HTMLElement | null
}

// a touch hold marks its block the way hovering the handle does, before
// the release opens the menu or a move drags the block
function highlightHeldNode() {
	const nodeEl = getCurrentNodeEl()
	if (nodeEl) {
		createDragOverlay(nodeEl)
	}
}

function handleDragHoverEnter() {
	hoveringDrag.value = true

	const nodeEl = getCurrentNodeEl()
	if (nodeEl) {
		createDragOverlay(nodeEl)
	}
}

function handleDragHoverLeave() {
	hoveringDrag.value = false

	if (hookMenuOpen.value || nodeActionMenuOpen.value) {
		return
	}

	removeDragOverlay()
}

// focus moving between the handle's own buttons is not a leave
function handleDragFocusOut(e: FocusEvent) {
	const handle = e.currentTarget as HTMLElement
	if (
		e.relatedTarget instanceof globalThis.Node &&
		handle.contains(e.relatedTarget)
	) {
		return
	}

	handleDragHoverLeave()
}

function createDragOverlay(nodeEl: HTMLElement) {
	showHighlight(
		nodeEl.getBoundingClientRect(),
		highlightOverlayByNodeType(props.editor, hoveredNodePos.value ?? 0, nodeEl),
	)
}

function removeDragOverlay() {
	hideHighlight()
}

function dragStart(e: DragEvent) {
	if (isReadOnlyOrDiff.value) {
		e.preventDefault()
		return
	}

	document.documentElement.classList.add(
		cn("cursor-grabbing!"),
		cn("[&_*]:cursor-grabbing!"),
	)
}

function dragEnd() {
	document.documentElement.classList.remove(
		cn("cursor-grabbing!"),
		cn("[&_*]:cursor-grabbing!"),
	)
}
</script>

<template>
	<DragHandle
		:editor="props.editor"
		:provider="props.dataSyncProvider"
		:locked="isLocked"
		:on-drag-cancel="dragEnd"
		class="z-drag-handle pr-1 transition-[opacity,visibility] duration-100 lg:pr-1.5 [@media(hover:none)]:pointer-events-none! [@media(hover:none)]:opacity-0!"
		@node-change="handleNodeHover"
		@node-move="handleNodeMove"
		@node-hold="highlightHeldNode"
		@node-long-press="nodeActionMenuOpen = true"
		@node-hold-end="removeDragOverlay"
		@mouseenter="handleDragHoverEnter"
		@mouseleave="handleDragHoverLeave"
		@focusin="handleDragHoverEnter"
		@focusout="handleDragFocusOut"
		@dragstart="dragStart"
		@dragend="dragEnd"
	>
		<!--
			the narrow handle keeps a smaller gap to the block, which centres it
			over the hook diff marker below it
		-->
		<div
			class="flex flex-col items-center gap-0.25 rounded-md bg-background-translucent lg:flex-row"
		>
			<ShadcnUiDropdownMenu
				v-if="!compactHandles"
				@update:open="(value: boolean) => (hookMenuOpen = value)"
			>
				<ShadcnUiDropdownMenuTrigger as-child>
					<div
						:data-menu-open="hookMenuOpen ? '' : undefined"
						:class="
							cn(
								'flex size-5.5 cursor-pointer items-center justify-center rounded-md text-foreground/50',
								'hover:bg-sidebar-accent/50 active:bg-sidebar-accent data-menu-open:bg-sidebar-accent/50 data-menu-open:active:bg-sidebar-accent/50',
							)
							// we cannot have a @mousedown.stop.prevent here
							// because the 'active' state would not be applied
						"
					>
						<Icon
							:data-hook-status="hoveredMetadata?.nodeHookStatus"
							name="mingcute:leaf-line"
							:class="cn('mt-0.25 size-4.5', HOOK_ICON_STATUS_CLASS)"
						/>
					</div>
					<span class="sr-only">
						{{ $t("editor.hook-handle.screen-reader-hint") }}
					</span>
				</ShadcnUiDropdownMenuTrigger>
				<ShadcnUiDropdownMenuContent side="right" align="start" loop>
					<HookMenuContent
						:active-branch-hooks="processedActiveBranchHooks"
						:target-branch-hooks="props.targetBranchHooks"
						:node-id="hoveredMetadata?.nodeId || null"
						@open-settings="(target: 'github') => emit('open-settings', target)"
					/>
				</ShadcnUiDropdownMenuContent>
			</ShadcnUiDropdownMenu>
			<ShadcnUiDropdownMenu v-model:open="nodeActionMenuOpen">
				<ShadcnUiDropdownMenuTrigger as-child>
					<div
						:data-menu-open="nodeActionMenuOpen ? '' : undefined"
						:class="
							cn(
								'flex h-5 w-3 items-center justify-center rounded-sm text-foreground/50 lg:h-5.5 lg:w-4 lg:rounded-md',
								'hover:bg-sidebar-accent/50 active:bg-sidebar-accent data-menu-open:bg-sidebar-accent/50 data-menu-open:active:bg-sidebar-accent/50',
								isReadOnlyOrDiff ? 'cursor-pointer' : 'cursor-grab',
							)
						"
					>
						<div class="relative h-5 w-3 overflow-hidden lg:h-5 lg:w-4">
							<Icon
								name="mingcute:dots-line"
								class="absolute top-1/2 left-1/2 size-5 -translate-x-1/2 -translate-y-1/2"
							/>
						</div>
					</div>
					<span class="sr-only">
						{{ $t("editor.drag-handle.screen-reader-hint") }}
					</span>
				</ShadcnUiDropdownMenuTrigger>
				<ShadcnUiDropdownMenuContent
					class="select-none"
					side="left"
					align="start"
					loop
				>
					<template v-if="compactHandles || cannotHover">
						<HookMenuContent
							:active-branch-hooks="processedActiveBranchHooks"
							:target-branch-hooks="props.targetBranchHooks"
							:node-id="hoveredMetadata?.nodeId || null"
							@open-settings="
								(target: 'github') => emit('open-settings', target)
							"
						/>
						<ShadcnUiDropdownMenuSeparator />
					</template>
					<CoreMenu
						:editor="props.editor"
						:data-sync-provider="props.dataSyncProvider"
						:hovered="hoveredMetadata"
						@add-node-comment="(pos: number) => emit('add-node-comment', pos)"
						@open-node-comment="(pos: number) => emit('open-node-comment', pos)"
						@delete-node-comment="
							(pos: number) => emit('delete-node-comment', pos)
						"
					/>
				</ShadcnUiDropdownMenuContent>
			</ShadcnUiDropdownMenu>
		</div>
	</DragHandle>
</template>
