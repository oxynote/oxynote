import { InputRule } from "@tiptap/core"
import { Fragment, type Node as PMNode, type Schema } from "@tiptap/pm/model"
import {
	type EditorState,
	Plugin,
	PluginKey,
	TextSelection,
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

// a paragraph that is one markdown table row, such as "| Name | Owner |",
// when Enter is pressed at its end. The row has to start and end with a
// pipe, because a single pipe is common in plain text.
const PIPE_ROW = /^\|((?:[^|\n]*\|)+) *\n$/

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
	addInputRules() {
		return [
			preventTiptapInputRuleInNode(
				new InputRule({ find: PIPE_ROW, handler: insertTableFromRow }),
				[],
				true,
			),
		]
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
// cells. The header cells hold the inline content of headers, in order.
export function createTable(
	schema: Schema,
	rows: number,
	columns: number,
	headers: Fragment[] = [],
): PMNode | null {
	const table = schema.nodes[TABLE_NAME]
	const row = schema.nodes[TABLE_ROW_NAME]
	const header = schema.nodes[TABLE_HEADER_NAME]
	const cell = schema.nodes[TABLE_CELL_NAME]
	const paragraph = schema.nodes[Paragraph.name]

	if (!table || !row || !header || !cell || !paragraph) {
		return null
	}

	const tableRows = Array.from({ length: rows }, (_, index) =>
		row.create(
			null,
			Array.from({ length: columns }, (__, column) => {
				const inline = index === 0 ? headers[column] : undefined
				const content = inline?.size ? paragraph.create(null, inline) : null

				// eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- createAndFill only gives null when it cannot build the required content, and a cell's paragraph always can
				return (index === 0 ? header : cell).createAndFill(null, content)!
			}),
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

// insertTableFromRow turns the paragraph of a markdown table row into a
// table. The row's cells become the header, and the caret goes to the
// empty body row below it. The rule only sees the last 500 characters
// before the caret. So the row must fill the whole paragraph, or Enter
// leaves it as text.
function insertTableFromRow({
	state,
	range,
}: {
	state: EditorState
	range: { from: number; to: number }
}): null | undefined {
	const $from = state.doc.resolve(range.from)
	if (range.from !== $from.start() || range.to !== $from.end()) {
		return null
	}

	const headers = rowCells($from.parent)
	const table = headers.length
		? createTable(state.schema, 2, headers.length, headers)
		: null

	if (!table) {
		return null
	}

	const start = $from.before()
	const { tr } = state
	tr.replaceWith(start, $from.after(), table)
	tr.setSelection(
		TextSelection.near(tr.doc.resolve(start + 1 + table.child(0).nodeSize)),
	)

	return undefined
}

// rowCells cuts a paragraph that holds a markdown table row into the
// content between its pipes. Marks, links and comments stay on the text.
// Each cell drops the spaces around it. As in markdown, "\|" is a pipe
// inside a cell, and the backslash goes. Any other backslash stays as
// typed, but it still escapes the next character, so "\\|" ends a cell.
// A row that does not end with a pipe of its own has no cells.
function rowCells(paragraph: PMNode): Fragment[] {
	// an inline leaf node takes one position, so it reads as one character
	// here too, and an index in text is a position in the paragraph
	const text = paragraph.textBetween(0, paragraph.content.size, "", "\ufffc")
	const pipes: number[] = []
	const escapes: number[] = []

	for (let at = 0; at < text.length; at++) {
		if (text[at] === "\\" && at + 1 < text.length) {
			if (text[at + 1] === "|") {
				escapes.push(at)
			}

			at++
		} else if (text[at] === "|") {
			pipes.push(at)
		}
	}

	if (pipes[pipes.length - 1] !== text.trimEnd().length - 1) {
		return []
	}

	return pipes.slice(1).map((end, index) => {
		const start = (pipes[index] ?? 0) + 1
		const raw = text.slice(start, end)
		const from = start + raw.length - raw.trimStart().length
		const to = end - (raw.length - raw.trimEnd().length)
		let cell = Fragment.empty
		let at = from

		for (const escape of escapes) {
			if (escape >= from && escape < to) {
				cell = cell.append(paragraph.content.cut(at, escape))
				at = escape + 1
			}
		}

		return cell.append(paragraph.content.cut(at, to))
	})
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
