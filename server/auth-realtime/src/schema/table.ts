import { TableCell, TableHeader } from "@tiptap/extension-table"
import Paragraph from "@tiptap/extension-paragraph"

export { Table, TableRow } from "@tiptap/extension-table"

// the editor's table cells hold lines of text and keep only the two spans
// the table commands read
const cellContent = `${Paragraph.name}+`

function spanAttributes() {
	return {
		colspan: { default: 1 },
		rowspan: { default: 1 },
	}
}

export const TableBlockHeader = TableHeader.extend({
	content: cellContent,
	addAttributes() {
		return spanAttributes()
	},
})

export const TableBlockCell = TableCell.extend({
	content: cellContent,
	addAttributes() {
		return spanAttributes()
	},
})
