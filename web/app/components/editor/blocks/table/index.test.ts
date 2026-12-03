import {
	getExtensionField,
	getSchema,
	type Editor,
	type JSONContent,
} from "@tiptap/core"
import Blockquote from "@tiptap/extension-blockquote"
import Document from "@tiptap/extension-document"
import Paragraph from "@tiptap/extension-paragraph"
import Text from "@tiptap/extension-text"
import type { Node as PMNode } from "@tiptap/pm/model"
import {
	EditorState,
	NodeSelection,
	type Plugin,
	TextSelection,
	type Transaction,
} from "@tiptap/pm/state"
import type { EditorView } from "@tiptap/pm/view"
import { describe, it } from "vitest"
import {
	extensionContext,
	jsonDocBuilder,
	nodeType,
	paragraph,
	stateAt,
} from "~/components/editor/test-helpers"
import {
	TABLE_CELL_NAME,
	TABLE_HEADER_NAME,
	TABLE_NAME,
	TABLE_ROW_NAME,
} from "../node-names"
import {
	createTable,
	fixHeaderRows,
	TableBlock,
	TableBlockCell,
	TableBlockHeader,
} from "."
import { tableJSON, tableSchema } from "./test-helpers"

const docNode = jsonDocBuilder(tableSchema)

describe("TableBlock", () => {
	it("keeps the table out of node selection", ({ expect }) => {
		expect(nodeType(tableSchema, TABLE_NAME).spec.selectable).toBe(false)
	})

	it("renders the table through its own node view", ({ expect }) => {
		const addNodeView = getExtensionField<() => unknown>(
			TableBlock,
			"addNodeView",
			extensionContext(TableBlock, TABLE_NAME),
		)

		expect(addNodeView()).toBeTypeOf("function")
	})

	it("turns a body cell in the header row back into a header cell", ({
		expect,
	}) => {
		const state = withPlugins(docNode(table()))
		const tr = state.tr.setNodeMarkup(2, nodeType(tableSchema, TABLE_CELL_NAME))

		const after = state.apply(tr)

		expect(cellTypes(after.doc)).toEqual(expectedTypes())
	})

	it("turns a header cell in a body row back into a body cell", ({
		expect,
	}) => {
		const doc = docNode(table())
		const state = withPlugins(doc)
		const bodyCell = 1 + nodeAtChild(doc, 0).nodeSize + 1
		const tr = state.tr.setNodeMarkup(
			bodyCell,
			nodeType(tableSchema, TABLE_HEADER_NAME),
		)

		const after = state.apply(tr)

		expect(cellTypes(after.doc)).toEqual(expectedTypes())
	})

	it("deletes the whole table when the block handle selected it", ({
		expect,
	}) => {
		const state = withPlugins(docNode(table(), paragraph("after")))
		const selected = state.apply(
			state.tr.setSelection(NodeSelection.create(state.doc, 0)),
		)

		const after = selected.apply(selected.tr.deleteSelection())

		expect(after.doc.childCount).toBe(1)
		expect(after.doc.child(0).textContent).toBe("after")
	})

	it("selects the cell's text on a triple click in a cell", ({ expect }) => {
		const state = withPlugins(docNode(table()))
		const pos = textPos(state.doc, "b1") + 1

		const { handled, after } = tripleClick(state, pos)

		expect.soft(handled).toBe(true)
		expect.soft(after.selection).toBeInstanceOf(TextSelection)
		expect.soft(after.selection.from).toBe(pos - 1)
		expect.soft(after.selection.to).toBe(pos + 1)
	})

	it("leaves a triple click outside a table to the editor", ({ expect }) => {
		const state = withPlugins(docNode(table(), paragraph("after")))

		const { handled, after } = tripleClick(state, state.doc.content.size - 2)

		expect.soft(handled).toBe(false)
		expect.soft(after).toBe(state)
	})

	it("leaves a transaction that changes no document alone", ({ expect }) => {
		const state = withPlugins(docNode(table()))

		const after = state.apply(state.tr.setMeta("noop", true))

		expect(after.doc).toBe(state.doc)
	})
})

describe("TableBlockHeader", () => {
	it("holds lines of text and keeps only the cell spans", ({ expect }) => {
		const header = nodeType(tableSchema, TABLE_HEADER_NAME)

		expect.soft(header.spec.content).toBe("paragraph+")
		expect
			.soft(Object.keys(ownAttributes(TableBlockHeader)))
			.toEqual(["colspan", "rowspan"])
		expect.soft(TableBlockHeader.name).toBe(TABLE_HEADER_NAME)
	})
})

describe("TableBlockCell", () => {
	it("holds lines of text and keeps only the cell spans", ({ expect }) => {
		const cell = nodeType(tableSchema, TABLE_CELL_NAME)

		expect.soft(cell.spec.content).toBe("paragraph+")
		expect
			.soft(Object.keys(ownAttributes(TableBlockCell)))
			.toEqual(["colspan", "rowspan"])
		expect.soft(TableBlockCell.name).toBe(TABLE_CELL_NAME)
	})
})

describe("createTable", () => {
	it("builds a header row over empty body rows", ({ expect }) => {
		const table = createTable(tableSchema, 3, 2)

		expect.soft(table?.type.name).toBe(TABLE_NAME)
		expect.soft(table?.childCount).toBe(3)
		expect
			.soft(table && cellTypes(docNode(table.toJSON() as JSONContent)))
			.toEqual([
				[TABLE_HEADER_NAME, TABLE_HEADER_NAME],
				[TABLE_CELL_NAME, TABLE_CELL_NAME],
				[TABLE_CELL_NAME, TABLE_CELL_NAME],
			])
		expect.soft(table?.textContent).toBe("")
	})

	it("answers null for a schema without tables", ({ expect }) => {
		const schema = getSchema([Document, Text, Paragraph])

		expect(createTable(schema, 3, 2)).toBeNull()
	})
})

describe("fixHeaderRows", () => {
	it("fixes a table inside another block", ({ expect }) => {
		const doc = docNode({ type: Blockquote.name, content: [table()] })
		const state = stateAt(doc, 5)
		const changed = state.apply(
			state.tr.setNodeMarkup(3, nodeType(tableSchema, TABLE_CELL_NAME)),
		)

		const fixed = fixHeaderRows(doc, changed)

		expect(fixed && cellTypes(fixed.doc)).toEqual(expectedTypes())
	})

	it("skips a table the transaction did not touch", ({ expect }) => {
		const broken = tableJSON(["x", "y"], ["x"], [["Other"], ["x1"]], "second")
		broken.content = broken.content?.map((row) => ({
			...row,
			content: row.content?.map((cell) => ({
				...cell,
				type: TABLE_HEADER_NAME,
			})),
		}))
		const doc = docNode(paragraph("intro"), broken)
		const state = stateAt(doc, 2)
		const changed = state.apply(state.tr.insertText("!", 2))

		expect(fixHeaderRows(doc, changed)).toBeNull()
	})

	it("answers null for a schema without table cells", ({ expect }) => {
		const schema = getSchema([Document, Text, Paragraph])
		const doc = schema.nodeFromJSON({
			type: "doc",
			content: [paragraph("intro")],
		})

		expect(fixHeaderRows(doc, stateAt(doc, 2))).toBeNull()
	})
})

// the attributes the extension itself declares, without the global ones
function ownAttributes(
	extension: typeof TableBlockCell,
): Record<string, unknown> {
	return getExtensionField<() => Record<string, unknown>>(
		extension,
		"addAttributes",
		extensionContext(extension, extension.name),
	)()
}

function table() {
	return tableJSON(
		["h", "r1"],
		["a", "b"],
		[
			["Service", "Team"],
			["a1", "b1"],
		],
	)
}

function expectedTypes(): string[][] {
	return [
		[TABLE_HEADER_NAME, TABLE_HEADER_NAME],
		[TABLE_CELL_NAME, TABLE_CELL_NAME],
	]
}

function withPlugins(doc: PMNode): EditorState {
	const plugins = getExtensionField<() => Plugin[]>(
		TableBlock,
		"addProseMirrorPlugins",
		extensionContext(TableBlock, TABLE_NAME, {
			isEditable: true,
		} as unknown as Editor),
	)()

	return EditorState.create({ doc: doc, plugins: plugins })
}

// tripleClick hands a triple click to the plugins in order, as the editor
// does, until one handles it
function tripleClick(
	state: EditorState,
	pos: number,
): { handled: boolean; after: EditorState } {
	let after = state
	const view = {
		state: state,
		dispatch: (tr: Transaction) => {
			after = state.apply(tr)
		},
	} as unknown as EditorView
	const handled = state.plugins.some(
		(plugin) =>
			plugin.props.handleTripleClick?.call(
				plugin,
				view,
				pos,
				{} as MouseEvent,
			) === true,
	)

	return { handled: handled, after: after }
}

function textPos(doc: PMNode, text: string): number {
	let found = -1

	doc.descendants((node, pos) => {
		if (node.isText && node.text === text) {
			found = pos
		}

		return true
	})

	return found
}

function nodeAtChild(doc: PMNode, row: number): PMNode {
	const table = doc.child(0)

	return table.child(row)
}

function cellTypes(doc: PMNode): string[][] {
	const types: string[][] = []

	doc.descendants((node) => {
		if (node.type.name === TABLE_ROW_NAME) {
			const row: string[] = []
			node.forEach((cell) => row.push(cell.type.name))
			types.push(row)
		}

		return node.type.name !== TABLE_ROW_NAME
	})

	return types
}
