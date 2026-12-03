import type { Node as PMNode } from "@tiptap/pm/model"
import {
	type EditorState,
	TextSelection,
	type Transaction,
} from "@tiptap/pm/state"
import {
	addColumn,
	addRow,
	removeColumn,
	removeRow,
	TableMap,
	type TableRect,
} from "@tiptap/pm/tables"
import { TABLE_CELL_NAME, TABLE_HEADER_NAME } from "../node-names"

// how a column lines up its text. null is the default, along the start
// of each line.
export type ColumnAlign = "center" | "right" | null

// the place of a cell, counted from zero. Row 0 is the header row.
export interface TableCellIndex {
	row: number
	column: number
}

// caretCell answers which cell of the table at tablePos holds the caret,
// or null when the caret is somewhere else.
export function caretCell(
	state: EditorState,
	tablePos: number,
): TableCellIndex | null {
	const { $from } = state.selection

	for (let depth = $from.depth; depth > 2; depth--) {
		const name = $from.node(depth).type.name
		if (name !== TABLE_CELL_NAME && name !== TABLE_HEADER_NAME) {
			continue
		}

		if ($from.before(depth - 2) !== tablePos) {
			return null
		}

		return { row: $from.index(depth - 2), column: $from.index(depth - 1) }
	}

	return null
}

// cellText selects all text of the cell around pos, over every line. It
// answers null when pos is not inside a cell.
export function cellText(doc: PMNode, pos: number): TextSelection | null {
	const $pos = doc.resolve(pos)

	for (let depth = $pos.depth; depth > 0; depth--) {
		const name = $pos.node(depth).type.name
		if (name === TABLE_CELL_NAME || name === TABLE_HEADER_NAME) {
			// a cell holds only paragraphs, so one step in from each edge
			// is the start of its first line and the end of its last
			return TextSelection.create(
				doc,
				$pos.start(depth) + 1,
				$pos.end(depth) - 1,
			)
		}
	}

	return null
}

// columnAlign reads an alignment from the attrs or the HTML of a cell. A
// value it does not know is the default.
export function columnAlign(value: unknown): ColumnAlign {
	return value === "center" || value === "right" ? value : null
}

// alignColumn sets the alignment of every cell in the column at index.
export function alignColumn(
	tr: Transaction,
	tablePos: number,
	index: number,
	align: ColumnAlign,
) {
	const table = tableAt(tr, tablePos)
	const map = TableMap.get(table)

	for (let row = 0; row < map.height; row++) {
		const cellPos = tablePos + 1 + map.positionAt(row, index, table)
		const cell = tr.doc.nodeAt(cellPos)
		if (cell) {
			tr.setNodeMarkup(cellPos, null, { ...cell.attrs, align: align })
		}
	}
}

// insertRow adds an empty body row at index and puts the caret in its
// first cell.
export function insertRow(tr: Transaction, tablePos: number, index: number) {
	addRow(tr, tableRect(tr, tablePos), index)
	selectCell(tr, tablePos, { row: index, column: 0 })
}

// insertColumn adds an empty column at index and puts the caret in its
// header cell.
export function insertColumn(tr: Transaction, tablePos: number, index: number) {
	addColumn(tr, tableRect(tr, tablePos), index)
	selectCell(tr, tablePos, { row: 0, column: index })
}

// deleteRow removes a body row. Without its last body row the table is
// left with only its header, so the whole table goes instead.
export function deleteRow(tr: Transaction, tablePos: number, index: number) {
	const table = tableAt(tr, tablePos)
	if (table.childCount <= 2) {
		tr.delete(tablePos, tablePos + table.nodeSize)
		return
	}

	removeRow(tr, tableRect(tr, tablePos), index)
}

// deleteColumn removes a column, or the whole table with its last column.
export function deleteColumn(tr: Transaction, tablePos: number, index: number) {
	const table = tableAt(tr, tablePos)
	if (TableMap.get(table).width <= 1) {
		tr.delete(tablePos, tablePos + table.nodeSize)
		return
	}

	removeColumn(tr, tableRect(tr, tablePos), index)
}

// moveRow moves the row at from so it ends up at index to. The row node
// moves whole, so its uid and its cells' uids go with it.
export function moveRow(
	tr: Transaction,
	tablePos: number,
	from: number,
	to: number,
) {
	const table = tableAt(tr, tablePos)
	moveChild(tr, table, tablePos + 1, from, to)
}

// moveColumn moves the column at from so it ends up at index to, one cell
// per row. A row keeps its size, so the rows below keep their positions.
export function moveColumn(
	tr: Transaction,
	tablePos: number,
	from: number,
	to: number,
) {
	const table = tableAt(tr, tablePos)
	let rowPos = tablePos + 1

	table.forEach((row) => {
		moveChild(tr, row, rowPos + 1, from, to)
		rowPos += row.nodeSize
	})
}

function tableAt(tr: Transaction, tablePos: number): PMNode {
	const table = tr.doc.nodeAt(tablePos)
	if (!table) {
		throw new RangeError(`no table at ${String(tablePos)}`)
	}

	return table
}

// tableRect describes the whole table at tablePos to the table commands.
// They only read the map, the table and where its content starts.
function tableRect(tr: Transaction, tablePos: number): TableRect {
	const table = tableAt(tr, tablePos)

	return {
		map: TableMap.get(table),
		table: table,
		tableStart: tablePos + 1,
		left: 0,
		top: 0,
		right: 0,
		bottom: 0,
	}
}

function selectCell(tr: Transaction, tablePos: number, cell: TableCellIndex) {
	const table = tableAt(tr, tablePos)
	const cellPos =
		tablePos + 1 + TableMap.get(table).positionAt(cell.row, cell.column, table)

	tr.setSelection(TextSelection.near(tr.doc.resolve(cellPos + 1)))
}

// moveChild deletes the child at from of the parent whose content starts
// at contentStart, and inserts it again so it ends up at index to. A caret
// inside the child moves with it.
function moveChild(
	tr: Transaction,
	parent: PMNode,
	contentStart: number,
	from: number,
	to: number,
) {
	const child = parent.child(from)
	let childPos = contentStart
	let targetPos = contentStart

	for (let index = 0; index < from; index++) {
		childPos += parent.child(index).nodeSize
	}

	for (let index = 0, placed = 0; placed < to; index++) {
		if (index !== from) {
			targetPos += parent.child(index).nodeSize
			placed++
		}
	}

	const { selection } = tr
	const carried =
		selection instanceof TextSelection &&
		selection.from > childPos &&
		selection.to < childPos + child.nodeSize

	tr.delete(childPos, childPos + child.nodeSize)
	tr.insert(targetPos, child)

	if (carried) {
		tr.setSelection(
			TextSelection.create(
				tr.doc,
				targetPos + selection.anchor - childPos,
				targetPos + selection.head - childPos,
			),
		)
	}
}
