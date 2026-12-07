import {
	getExtensionField,
	getSchema,
	type Editor,
	type InputRule,
	type JSONContent,
} from "@tiptap/core"
import Blockquote from "@tiptap/extension-blockquote"
import Document from "@tiptap/extension-document"
import Paragraph from "@tiptap/extension-paragraph"
import Text from "@tiptap/extension-text"
import { Fragment, type Node as PMNode } from "@tiptap/pm/model"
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
	fixCells,
	TableBlock,
	TableBlockCell,
	TableBlockHeader,
} from "."
import { caretCell } from "./structure"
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

	it.for([
		{ name: "a row of cells", input: "| Name | Owner |\n", expected: true },
		{ name: "a row of one cell", input: "|a|\n", expected: true },
		{
			name: "a row with spaces after it",
			input: "| a | b |  \n",
			expected: true,
		},
		{ name: "a row without Enter", input: "| a | b |", expected: false },
		{
			name: "a row without its last pipe",
			input: "| a | b\n",
			expected: false,
		},
		{
			name: "a row without its first pipe",
			input: "a | b |\n",
			expected: false,
		},
		{ name: "a single pipe", input: "|\n", expected: false },
		{ name: "a row after other text", input: "x\n| a |\n", expected: false },
	])(
		"matches $name as a markdown table row: $expected",
		({ input, expected }, { expect }) => {
			const { find } = pipeRowRule()
			if (!(find instanceof RegExp)) {
				throw new Error("the table's input rule is not a regular expression")
			}

			expect(find.test(input)).toBe(expected)
		},
	)

	it.for([
		{
			name: "names its columns",
			input: "| Name | Owner |",
			expected: ["Name", "Owner"],
		},
		{
			name: "keeps an empty column",
			input: "| Name |  | Owner |",
			expected: ["Name", "", "Owner"],
		},
		{
			name: "keeps an escaped pipe inside its cell",
			input: "| a\\|b | c |",
			expected: ["a|b", "c"],
		},
		{
			name: "splits after an escaped backslash",
			input: "| a\\\\| b |",
			expected: ["a\\\\", "b"],
		},
	])(
		"turns a markdown row into a table that $name",
		({ input, expected }, { expect }) => {
			const doc = docNode(paragraph(input))

			const after = pressEnter(stateAt(doc, doc.content.size - 1))

			expect.soft(after.doc.childCount).toBe(1)
			expect.soft(after.doc.child(0).type.name).toBe(TABLE_NAME)
			expect
				.soft(rowTexts(after.doc))
				.toEqual([expected, expected.map(() => "")])
			expect.soft(caretCell(after, 0)).toEqual({ row: 1, column: 0 })
		},
	)

	it("keeps the marks of a markdown row's text in its header cells", ({
		expect,
	}) => {
		const doc = docNode({
			type: Paragraph.name,
			content: [
				{ type: "text", text: "| " },
				{ type: "text", text: "Guide", marks: [{ type: "bold" }] },
				{ type: "text", text: " | Owner |" },
			],
		})

		const after = pressEnter(stateAt(doc, doc.content.size - 1))
		const [guide, owner] = headerTexts(after.doc)

		expect.soft(guide?.text).toBe("Guide")
		expect.soft(guide?.marks.map((mark) => mark.type.name)).toEqual(["bold"])
		expect.soft(owner?.text).toBe("Owner")
		expect.soft(owner?.marks).toEqual([])
	})

	it("keeps an escaped pipe whose backslash has other marks", ({ expect }) => {
		const doc = docNode({
			type: Paragraph.name,
			content: [
				{ type: "text", text: "| a\\" },
				{ type: "text", text: "|b", marks: [{ type: "bold" }] },
				{ type: "text", text: " | c |" },
			],
		})

		const after = pressEnter(stateAt(doc, doc.content.size - 1))
		const header = after.doc.child(0).child(0)

		expect.soft(rowTexts(after.doc)[0]).toEqual(["a|b", "c"])
		expect
			.soft(
				header
					.child(0)
					.child(0)
					.content.content.map((text) => ({
						text: text.text,
						marks: text.marks.map((mark) => mark.type.name),
					})),
			)
			.toEqual([
				{ text: "a", marks: [] },
				{ text: "|b", marks: ["bold"] },
			])
	})

	it.for([
		{ name: "has no cells between its pipes", input: "| a \\|" },
		{ name: "ends in an escaped pipe", input: "| a | b \\|" },
	])("leaves a row as text that $name", ({ input }, { expect }) => {
		const doc = docNode(paragraph(input))
		const state = stateAt(doc, doc.content.size - 1)

		const after = pressEnter(state)

		expect(after.doc).toBe(state.doc)
	})

	it("leaves a markdown row as text when the rule sees only its end", ({
		expect,
	}) => {
		const doc = docNode(paragraph(`${"x".repeat(100)}|${"a".repeat(498)}|`))
		const state = stateAt(doc, doc.content.size - 1)

		const after = pressEnter(state)

		expect(after.doc).toBe(state.doc)
	})

	it("leaves a markdown row as text when Enter is pressed inside it", ({
		expect,
	}) => {
		const doc = docNode(paragraph("| a | b |"))
		const state = stateAt(doc, 1 + "| a |".length)

		const after = pressEnter(state)

		expect(after.doc).toBe(state.doc)
	})

	it("leaves a markdown row inside another block as text", ({ expect }) => {
		const doc = docNode({
			type: Blockquote.name,
			content: [paragraph("| a |")],
		})
		const state = stateAt(doc, doc.content.size - 2)

		const after = pressEnter(state)

		expect(after.doc).toBe(state.doc)
	})

	it("leaves a transaction that changes no document alone", ({ expect }) => {
		const state = withPlugins(docNode(table()))

		const after = state.apply(state.tr.setMeta("noop", true))

		expect(after.doc).toBe(state.doc)
	})
})

describe("TableBlockHeader", () => {
	it("holds lines of text and keeps the cell spans and alignment", ({
		expect,
	}) => {
		const header = nodeType(tableSchema, TABLE_HEADER_NAME)

		expect.soft(header.spec.content).toBe("paragraph+")
		expect
			.soft(Object.keys(ownAttributes(TableBlockHeader)))
			.toEqual(["colspan", "rowspan", "align"])
		expect.soft(TableBlockHeader.name).toBe(TABLE_HEADER_NAME)
	})
})

describe("TableBlockCell", () => {
	it("holds lines of text and keeps the cell spans and alignment", ({
		expect,
	}) => {
		const cell = nodeType(tableSchema, TABLE_CELL_NAME)

		expect.soft(cell.spec.content).toBe("paragraph+")
		expect
			.soft(Object.keys(ownAttributes(TableBlockCell)))
			.toEqual(["colspan", "rowspan", "align"])
		expect.soft(TableBlockCell.name).toBe(TABLE_CELL_NAME)
	})

	it.for(["colspan", "rowspan"])(
		"reads a pasted %s as a single cell",
		(name, { expect }) => {
			const attribute = (
				ownAttributes(TableBlockCell) as Record<
					string,
					{ parseHTML: (element: HTMLElement) => unknown }
				>
			)[name]
			const element = {
				getAttribute: () => "3",
			} as unknown as HTMLElement

			expect(attribute?.parseHTML(element)).toBe(1)
		},
	)

	it.for([
		{
			name: "center",
			input: "center",
			expected: { style: "text-align: center" },
		},
		{ name: "right", input: "right", expected: { style: "text-align: right" } },
		{ name: "the default", input: null, expected: {} },
		{ name: "an unknown value", input: "justify", expected: {} },
	])("renders $name as the alignment", ({ input, expected }, { expect }) => {
		expect(alignAttribute().renderHTML({ align: input })).toEqual(expected)
	})

	it.for([
		{
			name: "a text-align style",
			input: { textAlign: "right", align: null },
			expected: "right",
		},
		{
			name: "a legacy align attribute",
			input: { textAlign: "", align: "center" },
			expected: "center",
		},
		{
			name: "a left alignment as the default",
			input: { textAlign: "left", align: null },
			expected: null,
		},
	])("reads the alignment from $name", ({ input, expected }, { expect }) => {
		const element = {
			style: { textAlign: input.textAlign },
			getAttribute: () => input.align,
		} as unknown as HTMLElement

		expect(alignAttribute().parseHTML(element)).toBe(expected)
	})
})

describe("createTable", () => {
	it("writes the given texts into the header row", ({ expect }) => {
		const table = createTable(
			tableSchema,
			2,
			3,
			["Name", "", "Owner"].map((text) =>
				text ? Fragment.from(tableSchema.text(text)) : Fragment.empty,
			),
		)

		expect(table && rowTexts(docNode(table.toJSON() as JSONContent))).toEqual([
			["Name", "", "Owner"],
			["", "", ""],
		])
	})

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

describe("fixCells", () => {
	it("fixes a table inside another block", ({ expect }) => {
		const doc = docNode({ type: Blockquote.name, content: [table()] })
		const state = stateAt(doc, 5)
		const changed = state.apply(
			state.tr.setNodeMarkup(3, nodeType(tableSchema, TABLE_CELL_NAME)),
		)

		const fixed = fixCells(doc, changed)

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

		expect(fixCells(doc, changed)).toBeNull()
	})

	it("answers null for a schema without table cells", ({ expect }) => {
		const schema = getSchema([Document, Text, Paragraph])
		const doc = schema.nodeFromJSON({
			type: "doc",
			content: [paragraph("intro")],
		})

		expect(fixCells(doc, stateAt(doc, 2))).toBeNull()
	})

	it("gives every cell the alignment of its column's header cell", ({
		expect,
	}) => {
		const json = table()
		const header = json.content?.[0]?.content?.[1]
		if (header) {
			header.attrs = { ...header.attrs, align: "right" }
		}
		const doc = docNode(json)
		const state = stateAt(doc, 3)
		const changed = state.apply(state.tr.insertText("!", 3))

		const fixed = fixCells(doc, changed)

		expect(fixed && cellAligns(fixed.doc)).toEqual([
			[null, "right"],
			[null, "right"],
		])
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

// pipeRowRule is the input rule that turns a markdown row into a table
function pipeRowRule(): InputRule {
	const [rule] = getExtensionField<() => InputRule[]>(
		TableBlock,
		"addInputRules",
		extensionContext(TableBlock, TABLE_NAME),
	)()
	if (!rule) {
		throw new Error("the table defines no input rule")
	}

	return rule
}

// pressEnter runs the table's input rule as the editor does when Enter is
// pressed at the caret. The rule writes into the one transaction its
// state hands out.
function pressEnter(state: EditorState): EditorState {
	const rule = pipeRowRule()
	const { $from } = state.selection
	// the editor hands the rule at most the last 500 characters before the
	// caret
	const text = `${$from.parent.textBetween(
		Math.max(0, $from.parentOffset - 500),
		$from.parentOffset,
	)}\n`
	const match = rule.find instanceof RegExp ? text.match(rule.find) : null

	if (!match) {
		return state
	}

	const tr = state.tr
	rule.handler({
		state: {
			doc: state.doc,
			schema: state.schema,
			selection: state.selection,
			tr: tr,
		},
		range: { from: $from.pos - match[0].length + 1, to: $from.pos },
		match: match,
		commands: {},
		chain: () => ({}),
		can: () => ({}),
	} as unknown as Parameters<InputRule["handler"]>[0])

	return tr.docChanged ? state.apply(tr) : state
}

// headerTexts lists the first text node of each header cell
function headerTexts(doc: PMNode): (PMNode | null | undefined)[] {
	const texts: (PMNode | null | undefined)[] = []
	doc
		.child(0)
		.firstChild?.forEach((cell) => texts.push(cell.firstChild?.firstChild))

	return texts
}

function rowTexts(doc: PMNode): string[][] {
	const texts: string[][] = []
	doc.child(0).forEach((row) => {
		const cells: string[] = []
		row.forEach((cell) => cells.push(cell.textContent))
		texts.push(cells)
	})

	return texts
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

// alignAttribute is the align attribute the cells declare
function alignAttribute() {
	const attributes = ownAttributes(TableBlockCell) as {
		align: {
			renderHTML: (attributes: { align: unknown }) => unknown
			parseHTML: (element: HTMLElement) => unknown
		}
	}

	return attributes.align
}

function cellAligns(doc: PMNode): unknown[][] {
	const aligns: unknown[][] = []

	doc.descendants((node) => {
		if (node.type.name === TABLE_ROW_NAME) {
			const row: unknown[] = []
			node.forEach((cell) => row.push(cell.attrs.align))
			aligns.push(row)

			return false
		}

		return true
	})

	return aligns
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
