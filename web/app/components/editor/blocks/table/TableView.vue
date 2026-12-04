<script lang="ts" setup>
import { NodeViewContent, nodeViewProps, NodeViewWrapper } from "@tiptap/vue-3"
import type { Node as PMNode } from "@tiptap/pm/model"
import type { Transaction } from "@tiptap/pm/state"
import { cn } from "#layers/ui/app/lib/utils"
import { DiffStatus } from "../../diff/position-map"
import {
	alignColumn,
	caretCell,
	columnAlign,
	deleteColumn,
	deleteRow,
	insertColumn,
	insertRow,
	moveColumn,
	moveRow,
	type ColumnAlign,
	type TableCellIndex,
} from "./structure"

// how many pixels the pointer moves before a press on a handle becomes a
// drag
const DRAG_THRESHOLD = 4
// a column is never narrower than this. A table that needs more room
// scrolls sideways.
const MIN_COLUMN_WIDTH_REM = 7.5
// the drop line's thickness in pixels, as its h-0.75 and w-0.75 classes
// draw it
const DROP_LINE_SIZE = 3

// the icon and the label key of each alignment
const ALIGNMENTS = new Map<ColumnAlign, { icon: string; label: string }>([
	[
		null,
		{
			icon: "mingcute:align-left-line",
			label: "editor.table.column-menu.align-left",
		},
	],
	[
		"center",
		{
			icon: "mingcute:align-center-line",
			label: "editor.table.column-menu.align-center",
		},
	],
	[
		"right",
		{
			icon: "mingcute:align-right-line",
			label: "editor.table.column-menu.align-right",
		},
	],
])

type Axis = "row" | "column"

// a row's or a column's place along its axis, measured from the table's
// top or left edge
// inner is the same inside the cells' borders
interface Span {
	start: number
	size: number
	inner: { start: number; size: number }
}

const props = defineProps(nodeViewProps)

const { t } = useI18n()
const { isEditableAndUnlocked } = useEditorMeta()
const editorStore = useEditorStore()

const tableElem = useTemplateRef<HTMLTableElement>("tableElem")
const scrollerElem = useTemplateRef<HTMLElement>("scrollerElem")
const ghostBodyElem = useTemplateRef<HTMLElement>("ghostBodyElem")
const hovered = ref<TableCellIndex | null>(null)
const caret = ref<TableCellIndex | null>(null)
const pointerInside = ref(false)
const menu = ref<{ axis: Axis; index: number } | null>(null)
const deletePreview = ref(false)
// x and y are where the pointer is in the window
const drag = ref<{
	axis: Axis
	from: number
	to: number
	x: number
	y: number
} | null>(null)
const rows = ref<Span[]>([])
const columns = ref<Span[]>([])
const tableSize = ref({ width: 0, height: 0 })
// the scroll box around the table: its border and the width it shows
const frame = ref({ left: 0, top: 0, width: 0 })
const scrollLeft = ref(0)

const rowCount = computed(() => props.node.childCount)
const columnCount = computed(() => props.node.firstChild?.childCount ?? 0)
const canEdit = computed(
	() => isEditableAndUnlocked.value && !editorStore.reviewableDiffActive,
)
// a table added or removed as a whole is filled as one block, so its
// header row drops its own fill
const filledWhole = computed(() => {
	const status = props.node.attrs.diffStatus as DiffStatus | null
	return status === DiffStatus.Added || status === DiffStatus.Removed
})
const target = computed(() => hovered.value ?? caret.value)
// an open menu or a drag holds its row or column, and hides the other
// handle
const held = computed(() => {
	if (menu.value) {
		return menu.value
	}

	return drag.value ? { axis: drag.value.axis, index: drag.value.from } : null
})
const activeRow = computed(() => {
	if (held.value) {
		return held.value.axis === "row" ? held.value.index : null
	}

	return target.value?.row ?? null
})
const activeColumn = computed(() => {
	if (held.value) {
		return held.value.axis === "column" ? held.value.index : null
	}

	return target.value?.column ?? null
})
// the header row has no handle, so it can neither move nor go on its own
const rowHandleSpan = computed(() => {
	const row = activeRow.value
	return canEdit.value && row !== null && row > 0 ? rows.value[row] : undefined
})
// the column handle sits outside the scroll box, so it follows the scroll
// and hides while its column is scrolled out of view
const columnHandleLeft = computed(() => {
	const column = activeColumn.value
	const span = column === null ? undefined : columns.value[column]
	if (!canEdit.value || !span) {
		return null
	}

	const center = span.start + span.size / 2 - scrollLeft.value
	if (center < 0 || center > frame.value.width) {
		return null
	}

	// a handle on a whole pixel draws its dots sharp
	return Math.round(frame.value.left + center)
})
// the cells of the row or column highlighted under an open menu. Each
// cell is tinted inside its borders, so no border line changes colour.
const markedCells = computed(() => {
	const open = menu.value
	if (!open) {
		return []
	}

	const cells =
		open.axis === "row"
			? columns.value.map((_, column) => ({ row: open.index, column: column }))
			: rows.value.map((_, row) => ({ row: row, column: open.index }))

	return cells.map(({ row, column }) => ({
		key: `${String(row)}-${String(column)}`,
		style: cellBox(row, column),
	}))
})
// the alignment of the column whose menu is open
const menuColumnAlign = computed(() => {
	const open = menu.value
	if (open?.axis !== "column") {
		return null
	}

	return columnAlign(props.node.firstChild?.maybeChild(open.index)?.attrs.align)
})
// the columns whose alignment changed, for the diff. The header cell of
// such a column keeps the old cell as oldNode. The marker sits at the end
// of the header cell, or at its start when the text now lines up at the
// end. Both are set from the left, because the box it sits in is only as
// wide as the scroller and a wide table goes past it.
const alignChanges = computed(() => {
	if (props.node.attrs.diffStatus !== DiffStatus.Modified) {
		return []
	}

	const header = props.node.firstChild
	const headerRow = rows.value[0]?.inner

	if (!header || !headerRow) {
		return []
	}

	const changes: {
		column: number
		from: ColumnAlign
		to: ColumnAlign
		label: string
		atEnd: boolean
		style: Record<string, string>
	}[] = []

	header.forEach((cell, _, column) => {
		const old = cell.attrs.oldNode as { attrs?: { align?: unknown } } | null
		const span = columns.value[column]?.inner
		const from = columnAlign(old?.attrs?.align)
		const to = columnAlign(cell.attrs.align)

		if (!old || !span || from === to) {
			return
		}

		const top = px(headerRow.start + headerRow.size / 2)
		const atEnd = to !== "right"
		changes.push({
			column: column,
			from: from,
			to: to,
			label: t("editor.table.diff.align-change", {
				from: t(ALIGNMENTS.get(from)?.label ?? ""),
				to: t(ALIGNMENTS.get(to)?.label ?? ""),
			}),
			atEnd: atEnd,
			style: {
				top: top,
				left: atEnd
					? `calc(${px(span.start + span.size)} - 0.5rem)`
					: `calc(${px(span.start)} + 0.5rem)`,
			},
		})
	})

	return changes
})
const tableClass = computed(() =>
	cn(
		"my-0! w-full table-fixed! border-separate border-spacing-0 text-[length:inherit]! leading-[inherit]!",
		"[&_:is(td,th)]:border-t [&_:is(td,th)]:border-l [&_:is(td,th)]:border-border [&_:is(td,th)]:px-3! [&_:is(td,th)]:py-1.75! [&_:is(td,th)]:text-start [&_:is(td,th)]:align-top",
		"[&_p]:my-0! [&_tr:first-child>*]:border-t-0 [&_tr>*:first-child]:border-l-0",
		"[&_.selectedCell]:bg-accent/50 [&_th]:font-medium",
		!filledWhole.value && "[&_th]:bg-muted",
	),
)
// the copy of a dragged column hangs from the pointer by its top centre,
// where the column's handle is. A row's copy sits by its left centre.
const ghostStyle = computed(() => {
	const current = drag.value
	if (!current) {
		return null
	}

	const width =
		current.axis === "row"
			? tableSize.value.width
			: (columns.value[current.from]?.size ?? 0)

	return { left: px(current.x), top: px(current.y), width: px(width) }
})
const dropLineStyle = computed(() => {
	const current = drag.value
	if (
		!current ||
		current.to === current.from ||
		current.to === current.from + 1
	) {
		return null
	}

	const spans = current.axis === "row" ? rows.value : columns.value
	const end =
		current.axis === "row" ? tableSize.value.height : tableSize.value.width
	// the line is centred on the border, as thick as a block's drop line.
	// At the table's edges it stays inside, so the scroll box never has
	// anything to scroll to.
	const centred = (spans[current.to]?.start ?? end) - DROP_LINE_SIZE / 2
	const at = Math.min(Math.max(centred, 0), end - DROP_LINE_SIZE)

	return current.axis === "row"
		? { top: px(at), left: "0", width: px(tableSize.value.width) }
		: { left: px(at), top: "0", height: px(tableSize.value.height) }
})

let press: { axis: Axis; index: number; x: number; y: number } | null = null
// a drag that ends on its handle still sends a click, which must not open
// the menu
let dropped = false
let measuredNode: PMNode | null = null

onMounted(() => {
	props.editor.on("transaction", onTransaction)
	props.editor.on("focus", updateCaret)
	props.editor.on("blur", updateCaret)
	updateCaret()
	measure()
})

onBeforeUnmount(() => {
	props.editor.off("transaction", onTransaction)
	props.editor.off("focus", updateCaret)
	props.editor.off("blur", updateCaret)
	stopPress()
})

// a table at its least width keeps its size while the scroller narrows
useResizeObserver([tableElem, scrollerElem], measure)

watch(menu, (open) => {
	deletePreview.value = false

	if (!open && !pointerInside.value) {
		hovered.value = null
	}
})

function px(value: number): string {
	return `${String(value)}px`
}

// cellBox is the box of a cell inside its borders
function cellBox(row: number, column: number) {
	const rowSpan = rows.value[row]?.inner
	const columnSpan = columns.value[column]?.inner

	return {
		top: px(rowSpan?.start ?? 0),
		left: px(columnSpan?.start ?? 0),
		width: px(columnSpan?.size ?? 0),
		height: px(rowSpan?.size ?? 0),
	}
}

// the editor hands this view its new node before it writes the new cells
// into the table. So the table is measured after the transaction, and only
// when its node changed. A menu, a press or a drag holds the index of its
// row or column. So when someone else adds, removes or moves one, the menu
// closes and the press or drag stops, before they act on the wrong one.
function onTransaction() {
	updateCaret()

	if (props.node === measuredNode) {
		return
	}

	if (
		(menu.value || press || drag.value) &&
		shape(props.node) !== shape(measuredNode)
	) {
		menu.value = null
		stopPress()
	}

	measure()
}

// shape lists the uids of a table's rows and of its header cells, so it
// changes when a row or a column is added, removed or moved
function shape(table: PMNode | null): string {
	const uids: unknown[] = []
	table?.forEach((row) => uids.push(row.attrs.uid))
	table?.firstChild?.forEach((cell) => uids.push(cell.attrs.uid))

	return JSON.stringify(uids)
}

function updateCaret() {
	const pos = props.getPos()
	caret.value =
		props.editor.isFocused && pos !== undefined
			? caretCell(props.editor.state, pos)
			: null
}

// measure reads where every row and column sits, so the handles and the
// marks need no layout reads of their own
function measure() {
	const table = tableElem.value
	if (!table) {
		return
	}

	measuredNode = props.node
	const origin = table.getBoundingClientRect()
	rows.value = Array.from(table.rows, (row) => {
		const rect = row.getBoundingClientRect()
		const cell = row.cells[0]
		const top = (cell?.getBoundingClientRect().top ?? rect.top) - origin.top

		return {
			start: rect.top - origin.top,
			size: rect.height,
			inner: {
				start: top + (cell?.clientTop ?? 0),
				size: cell?.clientHeight ?? rect.height,
			},
		}
	})
	columns.value = Array.from(table.rows[0]?.cells ?? [], (cell) => {
		const rect = cell.getBoundingClientRect()

		return {
			start: rect.left - origin.left,
			size: rect.width,
			inner: {
				start: rect.left - origin.left + cell.clientLeft,
				size: cell.clientWidth,
			},
		}
	})
	tableSize.value = { width: origin.width, height: origin.height }

	const scroller = scrollerElem.value
	if (scroller) {
		frame.value = {
			left: scroller.clientLeft,
			top: scroller.clientTop,
			width: scroller.clientWidth,
		}
	}
}

// a pointer that rests while the table appears under it only sends
// pointerover, so that counts as a move too
function onPointerMove(event: PointerEvent) {
	pointerInside.value = true
	if (drag.value || menu.value || !(event.target instanceof Element)) {
		return
	}

	const cell = event.target.closest("td, th")
	if (
		!(cell instanceof HTMLTableCellElement) ||
		cell.closest("table") !== tableElem.value ||
		!(cell.parentElement instanceof HTMLTableRowElement)
	) {
		return
	}

	hovered.value = { row: cell.parentElement.rowIndex, column: cell.cellIndex }
}

function onScroll(event: Event) {
	scrollLeft.value = (event.target as HTMLElement).scrollLeft
}

function onPointerLeave() {
	pointerInside.value = false
	if (!menu.value && !drag.value) {
		hovered.value = null
	}
}

// a press on a handle drags its row or column once the pointer moves. A
// press that stays put is a click, and the menu trigger opens on it. The
// press prevents its default, so the editor keeps its caret and no text
// gets selected.
function onHandlePointerDown(axis: Axis, event: PointerEvent) {
	const index = axis === "row" ? activeRow.value : activeColumn.value
	dropped = false

	if (event.button !== 0 || index === null) {
		return
	}

	event.preventDefault()
	press = { axis: axis, index: index, x: event.clientX, y: event.clientY }
	window.addEventListener("pointermove", onPressMove)
	window.addEventListener("pointerup", onPressEnd)
	window.addEventListener("pointercancel", stopPress)
}

function onPressMove(event: PointerEvent) {
	if (!press) {
		return
	}

	const distance =
		Math.abs(event.clientX - press.x) + Math.abs(event.clientY - press.y)
	if (!drag.value && distance < DRAG_THRESHOLD) {
		return
	}

	const starting = !drag.value
	menu.value = null
	drag.value = {
		axis: press.axis,
		from: press.index,
		to: dropIndex(press.axis, event),
		x: event.clientX,
		y: event.clientY,
	}

	if (starting) {
		void nextTick(fillGhost)
	}
}

// fillGhost copies the cells of the dragged row or column into the ghost
function fillGhost() {
	const body = ghostBodyElem.value
	const table = tableElem.value
	const current = drag.value

	if (!body || !table || !current) {
		return
	}

	if (current.axis === "row") {
		const row = table.rows[current.from]
		body.replaceChildren(...(row ? [row.cloneNode(true)] : []))

		return
	}

	body.replaceChildren(
		...Array.from(table.rows, (row, index) => {
			// a cell alone is only as tall as its own text, so each row
			// keeps the height it has in the table
			const copy = document.createElement("tr")
			copy.style.height = px(rows.value[index]?.size ?? 0)
			const cell = row.cells[current.from]

			if (cell) {
				copy.append(cell.cloneNode(true))
			}

			return copy
		}),
	)
}

function onPressEnd() {
	const dragged = drag.value
	stopPress()

	if (!dragged) {
		return
	}

	dropped = true
	const to = dragged.to > dragged.from ? dragged.to - 1 : dragged.to

	if (to !== dragged.from) {
		change((tr, pos) => {
			const move = dragged.axis === "row" ? moveRow : moveColumn
			move(tr, pos, dragged.from, to)
		})
	}
}

function onHandleClick(event: MouseEvent) {
	if (dropped) {
		dropped = false
		event.preventDefault()
	}
}

function stopPress() {
	press = null
	drag.value = null
	window.removeEventListener("pointermove", onPressMove)
	window.removeEventListener("pointerup", onPressEnd)
	window.removeEventListener("pointercancel", stopPress)
}

// dropIndex answers which border the pointer is nearest to. Border i sits
// before row or column i, and the last one closes the table. Nothing goes
// above the header row.
function dropIndex(axis: Axis, event: PointerEvent): number {
	const origin = tableElem.value?.getBoundingClientRect() ?? new DOMRect()
	const spans = axis === "row" ? rows.value : columns.value
	const at =
		axis === "row" ? event.clientY - origin.top : event.clientX - origin.left
	const borders = [
		...spans.map((span) => span.start),
		axis === "row" ? tableSize.value.height : tableSize.value.width,
	]
	let best = axis === "row" ? 1 : 0

	for (let index = best; index < borders.length; index++) {
		const border = borders[index] ?? 0
		if (Math.abs(border - at) < Math.abs((borders[best] ?? 0) - at)) {
			best = index
		}
	}

	return best
}

function setMenuOpen(axis: Axis, open: boolean) {
	if (!open) {
		menu.value = null
		return
	}

	const index = axis === "row" ? activeRow.value : activeColumn.value
	if (index !== null) {
		menu.value = { axis: axis, index: index }
	}
}

// the menu hands focus back to the editor, so the caret stays where the
// change put it
function onMenuCloseAutoFocus(event: Event) {
	event.preventDefault()
	props.editor.commands.focus(undefined, { scrollIntoView: false })
}

function change(edit: (tr: Transaction, tablePos: number) => void) {
	const pos = props.getPos()
	if (pos === undefined) {
		return
	}

	const tr = props.editor.state.tr
	edit(tr, pos)
	props.editor.view.dispatch(tr)
}

function menuAction(
	edit: (tr: Transaction, tablePos: number, index: number) => void,
) {
	const open = menu.value
	if (!open) {
		return
	}

	change((tr, pos) => {
		edit(tr, pos, open.index)
	})
}
</script>
<template>
	<NodeViewWrapper
		:id="props.node.attrs.uid"
		as="div"
		class="my-5 rounded-lg"
		:data-uid="props.node.attrs.uid"
		:data-node-comment-id="props.node.attrs.nodeCommentId"
		:data-diff-status="props.node.attrs.diffStatus"
		@pointerover="onPointerMove"
		@pointermove="onPointerMove"
		@pointerleave="onPointerLeave"
	>
		<div class="relative">
			<!-- the border sits on the scroll box, so a wide table scrolls
			inside it and both sides stay drawn -->
			<div
				ref="scrollerElem"
				class="[scrollbar-width:thin] overflow-x-auto overscroll-x-none rounded-lg border border-border"
				@scroll="onScroll"
			>
				<div class="relative">
					<table
						ref="tableElem"
						:class="tableClass"
						:style="{
							minWidth: `${String(columnCount * MIN_COLUMN_WIDTH_REM)}rem`,
						}"
					>
						<NodeViewContent as="tbody" />
					</table>
					<TransitionGroup
						enter-from-class="opacity-0"
						leave-to-class="opacity-0"
					>
						<div
							v-for="cell in markedCells"
							:key="cell.key"
							:class="
								cn(
									'pointer-events-none absolute transition-[opacity,background-color] duration-150',
									deletePreview ? 'bg-destructive/10' : 'bg-drag-target/20',
								)
							"
							:style="cell.style"
						/>
					</TransitionGroup>
					<ShadcnUiTooltip
						v-for="alignChange in alignChanges"
						:key="alignChange.column"
						:delay-duration="600"
					>
						<ShadcnUiTooltipTrigger as-child>
							<div
								:class="
									cn(
										'absolute z-10 flex -translate-y-1/2 items-center gap-1 rounded-md bg-muted p-0.5 select-none',
										alignChange.atEnd && '-translate-x-full',
									)
								"
								:style="alignChange.style"
							>
								<span class="sr-only">
									{{ alignChange.label }}
								</span>
								<span
									aria-hidden="true"
									class="flex rounded-sm bg-diff-removed p-0.5 text-diff-removed-foreground"
								>
									<Icon
										:name="ALIGNMENTS.get(alignChange.from)?.icon ?? ''"
										class="size-3.5"
									/>
								</span>
								<Icon
									aria-hidden="true"
									name="mingcute:arrow-right-line"
									class="size-3 shrink-0 self-center text-muted-foreground"
								/>
								<span
									aria-hidden="true"
									class="flex rounded-sm bg-diff-added p-0.5 text-diff-added-foreground"
								>
									<Icon
										:name="ALIGNMENTS.get(alignChange.to)?.icon ?? ''"
										class="size-3.5"
									/>
								</span>
							</div>
						</ShadcnUiTooltipTrigger>
						<ShadcnUiTooltipContent side="bottom">
							<i18n-t
								scope="global"
								keypath="editor.table.diff.align-change"
								tag="span"
							>
								<template #from>
									<span class="font-semibold">
										{{ $t(ALIGNMENTS.get(alignChange.from)?.label ?? "") }}
									</span>
								</template>
								<template #to>
									<span class="font-semibold">
										{{ $t(ALIGNMENTS.get(alignChange.to)?.label ?? "") }}
									</span>
								</template>
							</i18n-t>
						</ShadcnUiTooltipContent>
					</ShadcnUiTooltip>
					<div
						v-if="dropLineStyle"
						:class="
							cn(
								'pointer-events-none absolute z-10 rounded-full bg-drag-target',
								drag?.axis === 'row' ? 'h-0.75' : 'w-0.75',
							)
						"
						:style="dropLineStyle"
					/>
				</div>
			</div>
			<!-- the ghost lives in the body, so it floats over the sidebar too.
			There it needs the editor's text styles of its own. -->
			<Teleport v-if="ghostStyle" to="body">
				<div
					:class="
						cn(
							'pointer-events-none fixed z-draggable overflow-hidden rounded-lg border border-border bg-background text-2base opacity-75',
							'prose max-w-none prose-neutral dark:prose-invert',
							drag?.axis === 'row' ? '-translate-y-1/2' : '-translate-x-1/2',
						)
					"
					:style="ghostStyle"
				>
					<table :class="tableClass">
						<tbody ref="ghostBodyElem" />
					</table>
				</div>
			</Teleport>
			<ShadcnUiDropdownMenu
				v-if="columnHandleLeft !== null"
				:open="menu?.axis === 'column'"
				@update:open="(open: boolean) => setMenuOpen('column', open)"
			>
				<!-- the fill sits inside the border, so its corners are rounded-md
				less the border width -->
				<ShadcnUiDropdownMenuTrigger as-child>
					<button
						type="button"
						:class="
							cn(
								'absolute -top-1.5 z-10 flex h-3 w-6 -translate-x-1/2 cursor-grab touch-none items-center justify-center rounded-md border border-border bg-background text-foreground/50 before:absolute before:inset-0 before:rounded-[calc(var(--radius)-0.1875rem)] before:transition-colors hover:before:bg-sidebar-accent/50 active:before:bg-sidebar-accent data-[state=open]:before:bg-sidebar-accent/50',
								drag?.axis === 'column' && 'before:bg-sidebar-accent',
							)
						"
						:style="{ left: px(columnHandleLeft ?? 0) }"
						@pointerdown="onHandlePointerDown('column', $event)"
						@click.capture="onHandleClick"
					>
						<Icon
							name="mingcute:dots-line"
							class="relative size-3 shrink-0 rotate-90"
						/>
						<span class="sr-only">
							{{ $t("editor.table.column-handle") }}
						</span>
					</button>
				</ShadcnUiDropdownMenuTrigger>
				<ShadcnUiDropdownMenuContent
					class="select-none"
					side="bottom"
					align="start"
					loop
					@close-auto-focus="onMenuCloseAutoFocus"
				>
					<ShadcnUiDropdownMenuItem @click="menuAction(insertColumn)">
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-to-left-line" />
							<span>{{ $t("editor.table.column-menu.insert-left") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuItem
						@click="
							menuAction((tr, pos, index) => insertColumn(tr, pos, index + 1))
						"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-to-right-line" />
							<span>{{ $t("editor.table.column-menu.insert-right") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuSeparator />
					<ShadcnUiDropdownMenuItem
						:disabled="(menu?.index ?? 0) <= 0"
						@click="
							menuAction((tr, pos, index) =>
								moveColumn(tr, pos, index, index - 1),
							)
						"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-left-line" />
							<span>{{ $t("editor.table.column-menu.move-left") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuItem
						:disabled="(menu?.index ?? 0) >= columnCount - 1"
						@click="
							menuAction((tr, pos, index) =>
								moveColumn(tr, pos, index, index + 1),
							)
						"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-right-line" />
							<span>{{ $t("editor.table.column-menu.move-right") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuSeparator />
					<ShadcnUiDropdownMenuSub>
						<ShadcnUiDropdownMenuSubTrigger>
							<div class="flex w-full items-center gap-1">
								<Icon name="mingcute:align-left-line" />
								<span>{{ $t("editor.table.column-menu.align") }}</span>
							</div>
						</ShadcnUiDropdownMenuSubTrigger>
						<ShadcnUiDropdownMenuSubContent
							class="select-none"
							side="right"
							align="start"
							loop
						>
							<ShadcnUiDropdownMenuItem
								:active="menuColumnAlign === null"
								@click="
									menuAction((tr, pos, index) =>
										alignColumn(tr, pos, index, null),
									)
								"
							>
								<div class="flex min-w-0 flex-1 items-center gap-1">
									<Icon name="mingcute:align-left-line" />
									<span>{{ $t("editor.table.column-menu.align-left") }}</span>
								</div>
							</ShadcnUiDropdownMenuItem>
							<ShadcnUiDropdownMenuItem
								:active="menuColumnAlign === 'center'"
								@click="
									menuAction((tr, pos, index) =>
										alignColumn(tr, pos, index, 'center'),
									)
								"
							>
								<div class="flex min-w-0 flex-1 items-center gap-1">
									<Icon name="mingcute:align-center-line" />
									<span>{{ $t("editor.table.column-menu.align-center") }}</span>
								</div>
							</ShadcnUiDropdownMenuItem>
							<ShadcnUiDropdownMenuItem
								:active="menuColumnAlign === 'right'"
								@click="
									menuAction((tr, pos, index) =>
										alignColumn(tr, pos, index, 'right'),
									)
								"
							>
								<div class="flex min-w-0 flex-1 items-center gap-1">
									<Icon name="mingcute:align-right-line" />
									<span>{{ $t("editor.table.column-menu.align-right") }}</span>
								</div>
							</ShadcnUiDropdownMenuItem>
						</ShadcnUiDropdownMenuSubContent>
					</ShadcnUiDropdownMenuSub>
					<ShadcnUiDropdownMenuSeparator />
					<ShadcnUiDropdownMenuItem
						variant="destructive"
						@click="menuAction(deleteColumn)"
						@pointerenter="deletePreview = true"
						@pointerleave="deletePreview = false"
						@focus="deletePreview = true"
						@blur="deletePreview = false"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:delete-2-line" />
							<span>{{ $t("editor.table.column-menu.delete") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
				</ShadcnUiDropdownMenuContent>
			</ShadcnUiDropdownMenu>
			<ShadcnUiDropdownMenu
				v-if="rowHandleSpan"
				:open="menu?.axis === 'row'"
				@update:open="(open: boolean) => setMenuOpen('row', open)"
			>
				<!-- the fill sits inside the border, so its corners are rounded-md
				less the border width -->
				<ShadcnUiDropdownMenuTrigger as-child>
					<button
						type="button"
						:class="
							cn(
								'absolute -left-1.5 z-10 flex h-6 w-3 -translate-y-1/2 cursor-grab touch-none items-center justify-center rounded-md border border-border bg-background text-foreground/50 before:absolute before:inset-0 before:rounded-[calc(var(--radius)-0.1875rem)] before:transition-colors hover:before:bg-sidebar-accent/50 active:before:bg-sidebar-accent data-[state=open]:before:bg-sidebar-accent/50',
								drag?.axis === 'row' && 'before:bg-sidebar-accent',
							)
						"
						:style="{
							top: px(
								Math.round(
									frame.top + rowHandleSpan.start + rowHandleSpan.size / 2,
								),
							),
						}"
						@pointerdown="onHandlePointerDown('row', $event)"
						@click.capture="onHandleClick"
					>
						<Icon name="mingcute:dots-line" class="relative size-3 shrink-0" />
						<span class="sr-only">{{ $t("editor.table.row-handle") }}</span>
					</button>
				</ShadcnUiDropdownMenuTrigger>
				<ShadcnUiDropdownMenuContent
					class="select-none"
					side="bottom"
					align="start"
					loop
					@close-auto-focus="onMenuCloseAutoFocus"
				>
					<ShadcnUiDropdownMenuItem @click="menuAction(insertRow)">
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-to-up-line" />
							<span>{{ $t("editor.table.row-menu.insert-above") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuItem
						@click="
							menuAction((tr, pos, index) => insertRow(tr, pos, index + 1))
						"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-to-down-line" />
							<span>{{ $t("editor.table.row-menu.insert-below") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuSeparator />
					<ShadcnUiDropdownMenuItem
						:disabled="(menu?.index ?? 0) <= 1"
						@click="
							menuAction((tr, pos, index) => moveRow(tr, pos, index, index - 1))
						"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-up-line" />
							<span>{{ $t("editor.table.row-menu.move-up") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuItem
						:disabled="(menu?.index ?? 0) >= rowCount - 1"
						@click="
							menuAction((tr, pos, index) => moveRow(tr, pos, index, index + 1))
						"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:arrow-down-line" />
							<span>{{ $t("editor.table.row-menu.move-down") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
					<ShadcnUiDropdownMenuSeparator />
					<ShadcnUiDropdownMenuItem
						variant="destructive"
						@click="menuAction(deleteRow)"
						@pointerenter="deletePreview = true"
						@pointerleave="deletePreview = false"
						@focus="deletePreview = true"
						@blur="deletePreview = false"
					>
						<div class="flex w-full items-center gap-1">
							<Icon name="mingcute:delete-2-line" />
							<span>{{ $t("editor.table.row-menu.delete") }}</span>
						</div>
					</ShadcnUiDropdownMenuItem>
				</ShadcnUiDropdownMenuContent>
			</ShadcnUiDropdownMenu>
		</div>
	</NodeViewWrapper>
</template>
