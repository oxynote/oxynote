import { getSchema, type JSONContent } from "@tiptap/core"
import Blockquote from "@tiptap/extension-blockquote"
import Bold from "@tiptap/extension-bold"
import Document from "@tiptap/extension-document"
import Paragraph from "@tiptap/extension-paragraph"
import Text from "@tiptap/extension-text"
import { TableRow } from "@tiptap/extension-table"
import UniqueID from "../../tiptap-utils/unique-id"
import { DiffAttributes } from "../../diff/diff-attributes"
import {
	TABLE_CELL_NAME,
	TABLE_HEADER_NAME,
	TABLE_NAME,
	TABLE_ROW_NAME,
} from "../node-names"
import { TableBlock, TableBlockCell, TableBlockHeader } from "."

const nodes = [
	Document,
	Text,
	Paragraph,
	Blockquote,
	TableBlock,
	TableRow,
	TableBlockHeader,
	TableBlockCell,
]

const types = nodes.filter((node) => node !== Text).map((node) => node.name)

// the table nodes with the uid every node carries in the editor, the diff
// status the diff editor gives them, and one mark for text in cells
export const tableSchema = getSchema([
	...nodes,
	Bold,
	UniqueID.configure({ types: types, attributeName: "uid" }),
	DiffAttributes.configure({ types: types }),
])

// tableJSON builds a table from the ids of its rows and columns and the
// text of every cell. A cell's uid joins its column and row id, so a
// moved row or column carries the same uids as before.
export function tableJSON(
	rowIds: string[],
	columnIds: string[],
	texts: string[][],
	uid = "table",
): JSONContent {
	return {
		type: TABLE_NAME,
		attrs: { uid: uid },
		content: rowIds.map((rowId, row) => ({
			type: TABLE_ROW_NAME,
			attrs: { uid: rowId },
			content: columnIds.map((columnId, column) => {
				const cellText = texts[row]?.[column] ?? ""

				return {
					type: row === 0 ? TABLE_HEADER_NAME : TABLE_CELL_NAME,
					attrs: { uid: `${columnId}-${rowId}` },
					content: [
						{
							type: Paragraph.name,
							attrs: { uid: `p-${columnId}-${rowId}` },
							content: cellText
								? [{ type: "text", text: cellText }]
								: undefined,
						},
					],
				}
			}),
		})),
	}
}
