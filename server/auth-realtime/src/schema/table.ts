import { TableCell, TableHeader } from "@tiptap/extension-table"
import Paragraph from "@tiptap/extension-paragraph"

export { Table, TableRow } from "@tiptap/extension-table"

// the editor's table cells hold lines of text. They keep the two spans the
// table commands read, and the alignment of their column.
const cellContent = `${Paragraph.name}+`

function cellAttributes() {
	return {
		colspan: { default: 1 },
		rowspan: { default: 1 },
		align: { default: null },
	}
}

export const TableBlockHeader = TableHeader.extend({
	content: cellContent,
	addAttributes() {
		return cellAttributes()
	},
})

export const TableBlockCell = TableCell.extend({
	content: cellContent,
	addAttributes() {
		return cellAttributes()
	},
})
