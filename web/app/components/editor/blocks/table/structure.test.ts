import type { JSONContent } from "@tiptap/core"
import type { Node as PMNode } from "@tiptap/pm/model"
import type { EditorState, Transaction } from "@tiptap/pm/state"
import { describe, it } from "vitest"
import {
	jsonDocBuilder,
	paragraph,
	startOfText,
	stateAt,
} from "~/components/editor/test-helpers"
import { TABLE_CELL_NAME, TABLE_HEADER_NAME, TABLE_NAME } from "../node-names"
import {
	alignColumn,
	caretCell,
	cellText,
	columnAlign,
	deleteColumn,
	deleteRow,
	insertColumn,
	insertRow,
	moveColumn,
	moveRow,
} from "./structure"
import { tableJSON, tableSchema } from "./test-helpers"

const docNode = jsonDocBuilder(tableSchema)

describe("caretCell", () => {
	it.for([
		{ name: "a header cell", input: "Team", expected: { row: 0, column: 1 } },
		{ name: "a body cell", input: "c2", expected: { row: 2, column: 0 } },
	])("finds the caret in $name", ({ input, expected }, { expect }) => {
		const doc = docNode(paragraph("intro"), table())
		const cell = caretCell(stateAt(doc, startOfText(doc, input) + 1), 7)

		expect(cell).toEqual(expected)
	})

	it("answers null for a caret outside every table", ({ expect }) => {
		const doc = docNode(paragraph("intro"), table())

		expect(caretCell(stateAt(doc, 2), 7)).toBeNull()
	})

	it("answers null for a caret in another table", ({ expect }) => {
		const doc = docNode(
			table(),
			tableJSON(["x", "y1"], ["x"], [["Other"], ["x1"]], "second"),
		)
		const cell = caretCell(stateAt(doc, startOfText(doc, "x1") + 1), 0)

		expect(cell).toBeNull()
	})
})

describe("cellText", () => {
	it("selects every line of the cell", ({ expect }) => {
		const doc = docNode(twoLineTable())

		const selection = cellText(doc, startOfText(doc, "b1") + 1)

		expect.soft(selection?.from).toBe(startOfText(doc, "b1"))
		expect.soft(selection?.to).toBe(startOfText(doc, "more") + "more".length)
	})

	it("answers null outside every cell", ({ expect }) => {
		const doc = docNode(paragraph("intro"), table())

		expect(cellText(doc, 2)).toBeNull()
	})
})

describe("columnAlign", () => {
	it.for([
		{ name: "center", input: "center", expected: "center" },
		{ name: "right", input: "right", expected: "right" },
		{ name: "left as the default", input: "left", expected: null },
		{
			name: "a missing value as the default",
			input: undefined,
			expected: null,
		},
	])("reads $name", ({ input, expected }, { expect }) => {
		expect(columnAlign(input)).toBe(expected)
	})
})

describe("alignColumn", () => {
	it("sets the alignment of every cell in the column and keeps their uids", ({
		expect,
	}) => {
		const tr = stateAt(docNode(table()), 4).tr

		alignColumn(tr, 0, 1, "right")

		const cells = tr.doc
			.child(0)
			.content.content.map((row) => [
				row.child(0).attrs.align as unknown,
				row.child(1).attrs.align as unknown,
			])
		expect.soft(cells).toEqual([
			[null, "right"],
			[null, "right"],
			[null, "right"],
		])
		expect.soft(uids(tr.doc)).toEqual([
			["h", "a-h", "b-h"],
			["r1", "a-r1", "b-r1"],
			["r2", "a-r2", "b-r2"],
		])
	})
})

describe("insertRow", () => {
	it("adds an empty body row and puts the caret in its first cell", ({
		expect,
	}) => {
		const state = stateAt(docNode(table()), 4)
		const tr = state.tr

		insertRow(tr, 0, 2)

		expect.soft(texts(tr.doc)).toEqual([
			["Service", "Team"],
			["a1", "b1"],
			["", ""],
			["c2", "d2"],
		])
		expect
			.soft(cellTypes(tr.doc)[2])
			.toEqual([TABLE_CELL_NAME, TABLE_CELL_NAME])
		expect.soft(caretCell(stateOf(state, tr), 0)).toEqual({ row: 2, column: 0 })
	})
})

describe("insertColumn", () => {
	it("adds an empty column and puts the caret in its header cell", ({
		expect,
	}) => {
		const state = stateAt(docNode(table()), 4)
		const tr = state.tr

		insertColumn(tr, 0, 1)

		expect.soft(texts(tr.doc)).toEqual([
			["Service", "", "Team"],
			["a1", "", "b1"],
			["c2", "", "d2"],
		])
		expect
			.soft(cellTypes(tr.doc).map((row) => row[1]))
			.toEqual([TABLE_HEADER_NAME, TABLE_CELL_NAME, TABLE_CELL_NAME])
		expect.soft(caretCell(stateOf(state, tr), 0)).toEqual({ row: 0, column: 1 })
	})
})

describe("deleteRow", () => {
	it("removes the body row", ({ expect }) => {
		const tr = stateAt(docNode(table()), 4).tr

		deleteRow(tr, 0, 1)

		expect(texts(tr.doc)).toEqual([
			["Service", "Team"],
			["c2", "d2"],
		])
	})

	it("removes the whole table with its last body row", ({ expect }) => {
		const doc = docNode(
			paragraph("intro"),
			tableJSON(
				["h", "r1"],
				["a", "b"],
				[
					["Service", "Team"],
					["a1", "b1"],
				],
			),
		)
		const tr = stateAt(doc, 2).tr

		deleteRow(tr, 7, 1)

		expect(tr.doc.toJSON()).toEqual(docNode(paragraph("intro")).toJSON())
	})

	it("throws when no node sits at the position", ({ expect }) => {
		const doc = docNode(table())
		const tr = stateAt(doc, 4).tr

		expect(() => {
			deleteRow(tr, doc.content.size, 1)
		}).toThrow(RangeError)
	})
})

describe("deleteColumn", () => {
	it("removes the column", ({ expect }) => {
		const tr = stateAt(docNode(table()), 4).tr

		deleteColumn(tr, 0, 0)

		expect(texts(tr.doc)).toEqual([["Team"], ["b1"], ["d2"]])
	})

	it("removes the whole table with its last column", ({ expect }) => {
		const doc = docNode(
			paragraph("intro"),
			tableJSON(["h", "r1"], ["a"], [["Service"], ["a1"]]),
		)
		const tr = stateAt(doc, 2).tr

		deleteColumn(tr, 7, 0)

		expect(tr.doc.toJSON()).toEqual(docNode(paragraph("intro")).toJSON())
	})
})

describe("moveRow", () => {
	it("moves the row node with its uid and its cells' uids", ({ expect }) => {
		const tr = stateAt(docNode(table()), 4).tr

		moveRow(tr, 0, 1, 2)

		expect.soft(texts(tr.doc)).toEqual([
			["Service", "Team"],
			["c2", "d2"],
			["a1", "b1"],
		])
		expect.soft(uids(tr.doc)).toEqual([
			["h", "a-h", "b-h"],
			["r2", "a-r2", "b-r2"],
			["r1", "a-r1", "b-r1"],
		])
	})

	it("carries a caret inside the moved row", ({ expect }) => {
		const doc = docNode(table())
		const state = stateAt(doc, startOfText(doc, "b1") + 1)
		const tr = state.tr

		moveRow(tr, 0, 1, 2)

		const after = stateOf(state, tr)
		expect.soft(caretCell(after, 0)).toEqual({ row: 2, column: 1 })
		expect.soft(after.selection.$from.parent.textContent).toBe("b1")
		expect.soft(after.selection.$from.parentOffset).toBe(1)
	})

	it("leaves a caret outside the moved row in its own cell", ({ expect }) => {
		const doc = docNode(table())
		const state = stateAt(doc, startOfText(doc, "Team") + 2)
		const tr = state.tr

		moveRow(tr, 0, 2, 1)

		const after = stateOf(state, tr)
		expect.soft(caretCell(after, 0)).toEqual({ row: 0, column: 1 })
		expect.soft(after.selection.$from.parentOffset).toBe(2)
	})
})

describe("moveColumn", () => {
	it("moves every cell of the column and keeps the header row a header", ({
		expect,
	}) => {
		const tr = stateAt(docNode(table()), 4).tr

		moveColumn(tr, 0, 1, 0)

		expect.soft(texts(tr.doc)).toEqual([
			["Team", "Service"],
			["b1", "a1"],
			["d2", "c2"],
		])
		expect.soft(uids(tr.doc)).toEqual([
			["h", "b-h", "a-h"],
			["r1", "b-r1", "a-r1"],
			["r2", "b-r2", "a-r2"],
		])
		expect
			.soft(cellTypes(tr.doc)[0])
			.toEqual([TABLE_HEADER_NAME, TABLE_HEADER_NAME])
	})

	it("carries a caret inside a cell of the moved column", ({ expect }) => {
		const doc = docNode(table())
		const state = stateAt(doc, startOfText(doc, "c2") + 1)
		const tr = state.tr

		moveColumn(tr, 0, 0, 1)

		expect(caretCell(stateOf(state, tr), 0)).toEqual({ row: 2, column: 1 })
	})
})

// a two-column table with a header row and two body rows
function table(uid = "table"): JSONContent {
	return tableJSON(
		["h", "r1", "r2"],
		["a", "b"],
		[
			["Service", "Team"],
			["a1", "b1"],
			["c2", "d2"],
		],
		uid,
	)
}

// twoLineTable is table() with a second line in the cell b1
function twoLineTable(): JSONContent {
	const json = table()
	json.content?.[1]?.content?.[1]?.content?.push(paragraph("more"))

	return json
}

function stateOf(state: EditorState, tr: Transaction): EditorState {
	return state.apply(tr)
}

function tableIn(doc: PMNode): PMNode {
	const tables: PMNode[] = []
	doc.forEach((child) => {
		if (child.type.name === TABLE_NAME) {
			tables.push(child)
		}
	})

	const [first] = tables
	if (!first) {
		throw new Error("no table in the test document")
	}

	return first
}

function rowsOf(doc: PMNode): PMNode[] {
	const rows: PMNode[] = []
	tableIn(doc).forEach((row) => rows.push(row))

	return rows
}

function cellsOf(row: PMNode): PMNode[] {
	const cells: PMNode[] = []
	row.forEach((cell) => cells.push(cell))

	return cells
}

function texts(doc: PMNode): string[][] {
	return rowsOf(doc).map((row) => cellsOf(row).map((cell) => cell.textContent))
}

function cellTypes(doc: PMNode): string[][] {
	return rowsOf(doc).map((row) => cellsOf(row).map((cell) => cell.type.name))
}

function uids(doc: PMNode): string[][] {
	return rowsOf(doc).map((row) => [
		row.attrs.uid as string,
		...cellsOf(row).map((cell) => cell.attrs.uid as string),
	])
}
