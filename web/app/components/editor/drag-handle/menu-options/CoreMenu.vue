<script lang="ts" setup>
import type { HookGroupStatus } from "../../hooks/hook-status"
import type { Node } from "@tiptap/pm/model"
import type { Editor } from "@tiptap/vue-3"
import type { JSONContent } from "@tiptap/core"
import type { HocuspocusProvider } from "@hocuspocus/provider"
import DefaultOptions from "./DefaultOptions.vue"
import {
	SplitDocumentation,
	SplitDocumentationRightSide,
} from "../../blocks/split-documentation"
import SplitDocRightSideMenu from "./SplitDocRightSideMenu.vue"
import SplitDocMenu from "./SplitDocMenu.vue"
import {
	ParameterList,
	ParameterListItem,
} from "../../blocks/split-documentation/parameter-list"
import SplitDocParameterListMenu from "./SplitDocParameterListMenu.vue"
import SplitDocParameterListItemMenu from "./SplitDocParameterListItemMenu.vue"
import { deleteEmptyBlockGrids } from "../../blocks/grid"
import { stripNode } from "../../tiptap-utils/node"
import { BLOCK_GRID_NAMES, GRID_ITEM_NAMES } from "../../blocks/grid/utils"
import { isWideGrid } from "../../blocks/grid/screen-order"
import GridItemMenu from "./GridItemMenu.vue"
import { isNodeOrDescendantsBeingEditedByOther } from "../../collaboration"
import { showToastMessage } from "~/components/toast"
import { SUPPRESS_SCROLL_TO_SELECTION_META } from "../../scroll-control"

const props = defineProps<{
	editor: Editor
	dataSyncProvider: HocuspocusProvider | null | undefined
	hovered: {
		node: Node
		nodePos: number
		nodeId: string
		nodeHooks: DocumentHook[] | null
		nodeHookStatus: HookGroupStatus | null
	} | null
}>()
const emit = defineEmits<{
	(e: "add-node-comment" | "open-node-comment", pos: number): void
}>()

const { createCurrentUrl } = useCurrentUrl()

const editorStore = useEditorStore()
const { isEditable } = useEditorMeta()
const { canRoleEdit } = useAuthSession()
const isEditingDisabled = computed(() => {
	return !isEditable.value || editorStore.reviewableDiffActive
})
const canAddComment = computed(() => {
	// NOTE reviewable actions checks should be removed once we start using more branches
	return (
		canRoleEdit.value &&
		(isEditable.value || editorStore.branchReviewableActionsActive)
	)
})

// this is needed to keep track of the last valid hovered state
// when the menu is in the process of closing (and props.hovered becomes null)
// but we still need to know which buttons to show until the menu is fully
// closed (to avoid flicker and jumping menu items)
const lastValidHovered = useLastValidRef(() => {
	return props.hovered
		? {
				hovered: props.hovered,
				uid: props.editor.state.doc.nodeAt(props.hovered.nodePos)?.attrs.uid as
					string | null | undefined,
				insideSplitDocRightSide: isNodeInsideTiptapNode(
					props.editor.state,
					props.hovered.nodePos,
					[SplitDocumentationRightSide.name],
				),
				// can() only checks. A command would dispatch a transaction,
				// which reruns this getter, which dispatches again.
				hasNodeComment: props.editor
					.can()
					.hasNodeComment(props.hovered.nodePos),
			}
		: null
})
const hoveredState = computed(() => {
	return {
		lastData: lastValidHovered.value,
		hoverActive: !!props.hovered,
	}
})

const optTypes = computed(() => {
	if (!hoveredState.value.lastData) {
		return []
	}

	const res: string[] = []

	if (hoveredState.value.lastData.insideSplitDocRightSide) {
		res.push("split-doc-right-side")
	} else if (
		hoveredState.value.lastData.hovered.node.type.name === ParameterList.name
	) {
		res.push("split-doc-parameter-list")
	} else if (
		hoveredState.value.lastData.hovered.node.type.name ===
		ParameterListItem.name
	) {
		res.push("split-doc-parameter-list-item")
	} else if (
		hoveredState.value.lastData.hovered.node.type.name ===
		SplitDocumentation.name
	) {
		res.push("split-doc", "default")
	} else if (
		GRID_ITEM_NAMES.has(hoveredState.value.lastData.hovered.node.type.name)
	) {
		if (offersSize(hoveredState.value.lastData.hovered.nodePos)) {
			res.push("grid-item")
		}

		res.push("default")
	} else {
		res.push("default")
	}

	return res
})

const hasNodeComment = computed(() => {
	return lastValidHovered.value?.hasNodeComment ?? false
})

const nodeUid = computed(() => {
	return (
		(lastValidHovered.value?.hovered.node.attrs.uid as
			string | null | undefined) ?? null
	)
})

function resolveCurrentHoveredPos(
	pos: number,
	uid: string | null | undefined,
): number | null {
	const doc = props.editor.state.doc

	if (!uid) {
		return pos
	}

	const content = (doc as { content?: { size: number } }).content
	if (
		(content == null || pos <= content.size) &&
		doc.nodeAt(pos)?.attrs.uid === uid
	) {
		return pos
	}

	if (typeof doc.descendants !== "function") {
		return pos
	}

	let resolved: number | null = null
	doc.descendants((node, nodePos) => {
		if (node.attrs.uid === uid) {
			resolved = nodePos

			return false
		}
	})

	return resolved
}

async function addNodeComment() {
	if (!props.hovered) {
		return
	}

	const initialPos = props.hovered.nodePos
	const uid =
		(props.hovered.node.attrs.uid as string | null | undefined) ?? nodeUid.value

	// Wait for next tick to allow dropdown menu to fully close
	// before making document changes that trigger plugin updates
	await nextTick()

	const pos = resolveCurrentHoveredPos(initialPos, uid)
	if (pos === null) {
		return
	}

	emit("add-node-comment", pos)
}

function showNodeComment() {
	if (!props.hovered) {
		return
	}

	const uid =
		(props.hovered.node.attrs.uid as string | null | undefined) ?? nodeUid.value
	const pos = resolveCurrentHoveredPos(props.hovered.nodePos, uid)
	if (pos === null) {
		return
	}

	emit("open-node-comment", pos)
}

const { t } = useI18n({ useScope: "global" })

async function deleteBlock() {
	// Wait for next tick to allow dropdown menu to fully close
	// before making document changes that trigger plugin updates
	await nextTick()

	if (!props.hovered) {
		return
	}

	const pos = props.hovered.nodePos
	const node = props.editor.state.doc.nodeAt(pos)

	if (!node) {
		return
	}

	// check if another user is editing this node or any of its descendants
	if (
		isNodeOrDescendantsBeingEditedByOther(
			props.dataSyncProvider,
			props.editor.state.doc,
			pos,
		)
	) {
		showToastMessage("error", t("editor.errors.node-being-edited"))
		return
	}

	let tr = props.editor.state.tr.delete(pos, pos + node.nodeSize)

	// Clean up empty grids in the same transaction to avoid
	// position corruption from appendTransaction
	tr = deleteEmptyBlockGrids(tr)

	props.editor.view.dispatch(tr)
	props.editor.commands.focus(undefined, { scrollIntoView: false })
}

function copyLink() {
	const url = createCurrentUrl({ hash: nodeUid.value })
	void navigator.clipboard.writeText(url.toString())
}

function duplicateBlock() {
	if (props.hovered == null) {
		return
	}

	const pos = props.hovered.nodePos
	const node = props.editor.state.doc.nodeAt(pos)

	if (!node) {
		return
	}

	const insertPos = pos + node.nodeSize
	const clonedNode = stripNode(node.toJSON() as JSONContent)

	const chain = props.editor.chain()

	if (
		GRID_ITEM_NAMES.has(node.type.name) ||
		BLOCK_GRID_NAMES.has(node.type.name) ||
		node.type.name === "image"
	) {
		chain.setMeta(SUPPRESS_SCROLL_TO_SELECTION_META, true)
	}

	chain.focus().insertContentAt(insertPos, clonedNode).run()
}

// offersSize reports whether the menu offers a width and height for the
// block at pos. A grid that stacks its blocks shows each one at full width
// and one row tall. A size set there would only change the wide layout,
// which is out of view. So the menu offers no size there.
function offersSize(pos: number): boolean {
	const { state, view } = props.editor

	// the block can be gone by the time the menu opens
	if (pos > state.doc.content.size || !state.doc.nodeAt(pos)) {
		return false
	}

	if (!BLOCK_GRID_NAMES.has(state.doc.resolve(pos).parent.type.name)) {
		return true
	}

	const content = view.nodeDOM(pos)?.parentElement

	return (
		!(content instanceof HTMLElement) ||
		isWideGrid(content.getBoundingClientRect().width)
	)
}
</script>
<template>
	<div class="w-full">
		<template v-if="optTypes.includes('split-doc') && !isEditingDisabled">
			<SplitDocMenu :editor="props.editor" :hovered="props.hovered" />
			<ShadcnUiDropdownMenuSeparator />
		</template>
		<template
			v-if="optTypes.includes('split-doc-right-side') && !isEditingDisabled"
		>
			<SplitDocRightSideMenu :editor="props.editor" :hovered="props.hovered" />
			<ShadcnUiDropdownMenuSeparator />
		</template>
		<template
			v-if="optTypes.includes('split-doc-parameter-list') && !isEditingDisabled"
		>
			<SplitDocParameterListMenu
				:editor="props.editor"
				:hovered="props.hovered"
			/>
			<ShadcnUiDropdownMenuSeparator />
		</template>
		<template
			v-if="
				optTypes.includes('split-doc-parameter-list-item') && !isEditingDisabled
			"
		>
			<SplitDocParameterListItemMenu
				:editor="props.editor"
				:hovered="props.hovered"
			/>
			<ShadcnUiDropdownMenuSeparator />
		</template>
		<template v-if="optTypes.includes('grid-item') && !isEditingDisabled">
			<GridItemMenu :editor="props.editor" :hovered="props.hovered" />
			<ShadcnUiDropdownMenuSeparator />
		</template>
		<template v-if="optTypes.includes('default') && !isEditingDisabled">
			<DefaultOptions :editor="props.editor" :hovered="props.hovered" />
			<ShadcnUiDropdownMenuSeparator />
		</template>
		<ShadcnUiDropdownMenuItem v-if="nodeUid" @click="copyLink">
			<div class="flex w-full items-center gap-1">
				<Icon name="lucide:link" class="scale-x-[-1] transform" />
				<span>
					{{ $t("editor.drag-handle.options.copy-link") }}
				</span>
			</div>
		</ShadcnUiDropdownMenuItem>
		<ShadcnUiDropdownMenuItem v-if="!isEditingDisabled" @click="duplicateBlock">
			<div class="flex w-full items-center gap-1">
				<Icon name="lucide:copy" />
				<span>
					{{ $t("editor.drag-handle.options.default.duplicate-block") }}
				</span>
			</div>
		</ShadcnUiDropdownMenuItem>
		<template v-if="hasNodeComment">
			<ShadcnUiDropdownMenuItem @click="showNodeComment">
				<div class="flex w-full items-center gap-1">
					<Icon name="lucide:message-square-text" />
					<span>
						{{ $t("editor.drag-handle.options.open-node-comment") }}
					</span>
				</div>
			</ShadcnUiDropdownMenuItem>
		</template>
		<ShadcnUiDropdownMenuItem v-else-if="canAddComment" @click="addNodeComment">
			<div class="flex w-full items-center gap-1">
				<Icon name="lucide:message-square-plus" />
				<span>
					{{ $t("editor.drag-handle.options.add-node-comment") }}
				</span>
			</div>
		</ShadcnUiDropdownMenuItem>
		<ShadcnUiDropdownMenuItem v-if="!isEditingDisabled" @click="deleteBlock">
			<div class="flex w-full items-center gap-1">
				<Icon name="lucide:trash-2" />
				<span>
					{{ $t("editor.drag-handle.options.delete-block") }}
				</span>
			</div>
		</ShadcnUiDropdownMenuItem>
	</div>
</template>
