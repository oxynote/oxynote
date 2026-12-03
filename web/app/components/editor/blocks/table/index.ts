import type { Node as PMNode, Schema } from "@tiptap/pm/model"
import {
	type EditorState,
	Plugin,
	PluginKey,
	type Transaction,
} from "@tiptap/pm/state"
import type { EditorView } from "@tiptap/pm/view"
import { Table, TableCell, TableHeader } from "@tiptap/extension-table"
import { VueNodeViewRenderer } from "@tiptap/vue-3"
import Paragraph from "@tiptap/extension-paragraph"
import TableView from "./TableView.vue"
import { cellText, columnAlign } from "./structure"
import {
	TABLE_CELL_NAME,
	TABLE_HEADER_NAME,
	TABLE_NAME,
	TABLE_ROW_NAME,
} from "../node-names"

const CELL_CONTENT = `${Paragraph.name}+`

const cellFixKey = new PluginKey("tableCellFix")
const tripleClickKey = new PluginKey("tableTripleClick")

// the block handle selects the whole table to move or delete it.
// allowTableNodeSelection keeps that selection. Without it, the table
// plugin turns it into a selection of every cell, so a delete empties the
// cells and keeps the table.
export const TableBlock = Table.extend({
	selectable: false,
	addNodeView() {
		return VueNodeViewRenderer(TableView)
	},
	addProseMirrorPlugins() {
		return [
			// the table plugin turns a triple click into a cell selection,
			// which tints the cell. This comes first, so a triple click
			// selects the cell's text instead.
			new Plugin({
				key: tripleClickKey,
				props: { handleTripleClick: selectCellText },
			}),
			...(this.parent?.() ?? []),
			new Plugin({
				key: cellFixKey,
				appendTransaction: (transactions, oldState, newState) => {
					if (!transactions.some((tr) => tr.docChanged)) {
						return null
					}

					return fixCells(oldState.doc, newState)
				},
			}),
		]
	},
}).configure({ allowTableNodeSelection: true })

export const TableBlockHeader = TableHeader.extend({
	content: CELL_CONTENT,
	addAttributes() {
		return cellAttributes()
	},
})

export const TableBlockCell = TableCell.extend({
	content: CELL_CONTENT,
	addAttributes() {
		return cellAttributes()
	},
})

// createTable builds a table with a header row and body rows of empty
// cells.
export function createTable(
	schema: Schema,
	rows: number,
	columns: number,
): PMNode | null {
	const table = schema.nodes[TABLE_NAME]
	const row = schema.nodes[TABLE_ROW_NAME]
	const header = schema.nodes[TABLE_HEADER_NAME]
	const cell = schema.nodes[TABLE_CELL_NAME]

	if (!table || !row || !header || !cell) {
		return null
	}

	const tableRows = Array.from({ length: rows }, (_, index) =>
		row.create(
			null,
			Array.from({ length: columns }, () =>
				// eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- createAndFill only gives null when it cannot build the required content, and a cell's empty paragraph always can
				(index === 0 ? header : cell).createAndFill()!,
			),
		),
	)

	return table.create(null, tableRows)
}

// fixCells makes every cell in a table's first row a header cell, and
// every other cell a body cell. It also gives every cell the alignment of
// its column, which the header cell holds. A paste or a new row can bring
// cells that differ. Only tables that changed since oldDoc are checked. It
// returns null when no cell needed a fix.
export function fixCells(
	oldDoc: PMNode,
	state: EditorState,
): Transaction | null {
	const tr = state.tr
	const header = tr.doc.type.schema.nodes[TABLE_HEADER_NAME]
	const cell = tr.doc.type.schema.nodes[TABLE_CELL_NAME]

	if (!header || !cell) {
		return null
	}

	forEachChangedTable(oldDoc, tr.doc, 0, (table, pos) => {
		let rowPos = pos + 1

		const headerRow = table.firstChild

		table.forEach((row, _, rowIndex) => {
			const wanted = rowIndex === 0 ? header : cell
			let cellPos = rowPos + 1

			row.forEach((child, __, column) => {
				const align = columnAlign(
					headerRow?.maybeChild(column)?.attrs.align ?? null,
				)
				if (child.type !== wanted || child.attrs.align !== align) {
					tr.setNodeMarkup(cellPos, wanted, {
						...child.attrs,
						align: align,
					})
				}

				cellPos += child.nodeSize
			})

			rowPos += row.nodeSize
		})
	})

	return tr.docChanged ? tr : null
}

// selectCellText selects all text of the cell clicked. It answers false
// outside a cell, so the editor handles the click itself.
function selectCellText(view: EditorView, pos: number): boolean {
	const selection = cellText(view.state.doc, pos)
	if (!selection) {
		return false
	}

	view.dispatch(view.state.tr.setSelection(selection).setMeta("pointer", true))

	return true
}

// cells cannot be merged, but the table commands still read both spans.
// So a pasted merged cell reads as one cell, and the table plugin fills
// each row that is then short with empty cells. align is the alignment of
// the cell's column, drawn as its text-align.
function cellAttributes() {
	return {
		colspan: { default: 1, parseHTML: () => 1 },
		rowspan: { default: 1, parseHTML: () => 1 },
		align: {
			default: null,
			parseHTML: (element: HTMLElement) =>
				columnAlign(element.style.textAlign || element.getAttribute("align")),
			renderHTML: (attributes: { align?: unknown }) => {
				const align = columnAlign(attributes.align)
				return align ? { style: `text-align: ${align}` } : {}
			},
		},
	}
}

// forEachChangedTable calls found for every table in node that is not the
// same node at the same place in old. A child the transaction did not touch
// is the same object in both documents, so it is skipped.
function forEachChangedTable(
	old: PMNode | undefined,
	node: PMNode,
	offset: number,
	found: (table: PMNode, pos: number) => void,
) {
	node.forEach((child, childOffset, index) => {
		const before = old && index < old.childCount ? old.child(index) : undefined
		if (child === before) {
			return
		}

		const pos = offset + childOffset
		if (child.type.name === TABLE_NAME) {
			found(child, pos)
			return
		}

		if (!child.isTextblock && !child.isLeaf) {
			forEachChangedTable(before, child, pos + 1, found)
		}
	})
}
