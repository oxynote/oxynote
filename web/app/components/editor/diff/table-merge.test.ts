import type { JSONContent } from "@tiptap/core"
import { describe, it, vi } from "vitest"
import { tableJSON } from "~/components/editor/blocks/table/test-helpers"
import {
	TABLE_CELL_NAME,
	TABLE_HEADER_NAME,
} from "~/components/editor/blocks/node-names"
import { DEFAULT_MERGE_OPTIONS } from "./config"
import { DiffStatus } from "./position-map"
import { mergeTable } from "./table-merge"

const ROWS = ["h", "api", "checkout", "search"]
const COLUMNS = ["service", "team", "slo"]
const TEXTS = [
	["Service", "Team", "SLO"],
	["api-gateway", "Platform", "99.95%"],
	["checkout", "Payments", "99.9%"],
	["search", "Discovery", "99.5%"],
]

// the sign shape() writes for each cell status
const STATUS_SIGNS: Record<string, string> = {
	[DiffStatus.Unchanged]: "=",
	[DiffStatus.Added]: "+",
	[DiffStatus.Removed]: "-",
	[DiffStatus.Modified]: "~",
}

describe("mergeTable", () => {
	it("diffs the lines of a cell whose text changed and leaves the rest alone", ({
		expect,
	}) => {
		const merge = mergeStub()
		const edited = TEXTS.map((row) => [...row])
		edited[2] = ["checkout", "Billing", "99.9%"]

		const merged = mergeTable(
			original(),
			tableJSON(ROWS, COLUMNS, edited),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect.soft(shape(merged)).toEqual([
			["=Service", "=Team", "=SLO"],
			["=api-gateway", "=Platform", "=99.95%"],
			["=checkout", "~merged", "=99.9%"],
			["=search", "=Discovery", "=99.5%"],
		])
		expect.soft(merge).toHaveBeenCalledOnce()
		expect
			.soft(merge.mock.calls[0]?.map(paragraphText))
			.toEqual([["Payments"], ["Billing"]])
		expect.soft(merged.attrs?.oldNode).toBeNull()
	})

	it("keeps the old header cell of a column whose alignment changed", ({
		expect,
	}) => {
		const merge = mergeStub()
		const aligned = tableJSON(ROWS, COLUMNS, TEXTS)
		for (const row of aligned.content ?? []) {
			const cell = row.content?.[1]
			if (cell) {
				cell.attrs = { ...cell.attrs, align: "right" }
			}
		}
		const before = original()

		const merged = mergeTable(before, aligned, DEFAULT_MERGE_OPTIONS, merge)
		const oldNodes = (merged.content ?? []).map((row) =>
			(row.content ?? []).map((cell) => cell.attrs?.oldNode as unknown),
		)

		expect
			.soft(oldNodes[0])
			.toEqual([undefined, before.content?.[0]?.content?.[1], undefined])
		expect
			.soft(
				oldNodes
					.slice(1)
					.flat()
					.every((node) => !node),
			)
			.toBe(true)
		// the alignment counts as a change, so every cell of the column has
		// its lines diffed, and their text is the same on both sides
		expect
			.soft(merge.mock.calls)
			.toEqual(
				(before.content ?? []).map((row) => [
					row.content?.[1]?.content,
					row.content?.[1]?.content,
				]),
			)
	})

	it("fills an added row green and a removed row red in its old place", ({
		expect,
	}) => {
		const merge = mergeStub()

		const merged = mergeTable(
			original(),
			tableJSON(
				["h", "api", "checkout", "billing"],
				COLUMNS,
				[TEXTS[0], TEXTS[1], TEXTS[2], ["billing", "Payments", "99.9%"]].map(
					(row) => row ?? [],
				),
			),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect.soft(shape(merged)).toEqual([
			["=Service", "=Team", "=SLO"],
			["=api-gateway", "=Platform", "=99.95%"],
			["=checkout", "=Payments", "=99.9%"],
			["+billing", "+Payments", "+99.9%"],
			["-search", "-Discovery", "-99.5%"],
		])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("fills an added column green and a removed column red after it", ({
		expect,
	}) => {
		const merge = mergeStub()
		const merged = mergeTable(
			original(),
			tableJSON(
				ROWS,
				["service", "tier", "slo"],
				[
					["Service", "Tier", "SLO"],
					["api-gateway", "1", "99.95%"],
					["checkout", "1", "99.9%"],
					["search", "2", "99.5%"],
				],
			),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect.soft(shape(merged)).toEqual([
			["=Service", "+Tier", "-Team", "=SLO"],
			["=api-gateway", "+1", "-Platform", "=99.95%"],
			["=checkout", "+1", "-Payments", "=99.9%"],
			["=search", "+2", "-Discovery", "=99.5%"],
		])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("draws a moved row twice, red where it was and green where it is", ({
		expect,
	}) => {
		const merge = mergeStub()
		const merged = mergeTable(
			original(),
			tableJSON(["h", "search", "api", "checkout"], COLUMNS, [
				TEXTS[0] ?? [],
				TEXTS[3] ?? [],
				TEXTS[1] ?? [],
				TEXTS[2] ?? [],
			]),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect.soft(shape(merged)).toEqual([
			["=Service", "=Team", "=SLO"],
			["+search", "+Discovery", "+99.5%"],
			["=api-gateway", "=Platform", "=99.95%"],
			["=checkout", "=Payments", "=99.9%"],
			["-search", "-Discovery", "-99.5%"],
		])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("draws a moved column twice, red where it was and green where it is", ({
		expect,
	}) => {
		const merge = mergeStub()
		const merged = mergeTable(
			original(),
			tableJSON(
				ROWS,
				["service", "slo", "team"],
				TEXTS.map((row) => [row[0] ?? "", row[2] ?? "", row[1] ?? ""]),
			),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect.soft(shape(merged)).toEqual([
			["=Service", "+SLO", "=Team", "-SLO"],
			["=api-gateway", "+99.95%", "=Platform", "-99.95%"],
			["=checkout", "+99.9%", "=Payments", "-99.9%"],
			["=search", "+99.5%", "=Discovery", "-99.5%"],
		])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("keeps the old text in a moved row's red copy and the new text in its green one", ({
		expect,
	}) => {
		const merge = mergeStub()

		const merged = mergeTable(
			original(),
			tableJSON(["h", "search", "api", "checkout"], COLUMNS, [
				TEXTS[0] ?? [],
				["search", "Discovery", "99.9%"],
				TEXTS[1] ?? [],
				TEXTS[2] ?? [],
			]),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect.soft(shape(merged)[1]).toEqual(["+search", "+Discovery", "+99.9%"])
		expect.soft(shape(merged)[4]).toEqual(["-search", "-Discovery", "-99.5%"])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("leaves a cell empty and red where a new column crosses a removed row", ({
		expect,
	}) => {
		const merge = mergeStub()
		const merged = mergeTable(
			original(),
			tableJSON(
				["h", "api", "checkout"],
				["service", "team", "tier", "slo"],
				[
					["Service", "Team", "Tier", "SLO"],
					["api-gateway", "Platform", "1", "99.95%"],
					["checkout", "Payments", "1", "99.9%"],
				],
			),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect
			.soft(shape(merged)[3])
			.toEqual(["-search", "-Discovery", "-", "-99.5%"])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("keeps the header row first and its cells header cells", ({ expect }) => {
		const merge = mergeStub()
		const merged = mergeTable(
			original(),
			tableJSON(["h", "new", "api", "checkout", "search"], COLUMNS, [
				TEXTS[0] ?? [],
				["new", "Team", "1%"],
				...TEXTS.slice(1),
			]),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect
			.soft(cellTypes(merged)[0])
			.toEqual([TABLE_HEADER_NAME, TABLE_HEADER_NAME, TABLE_HEADER_NAME])
		expect
			.soft(cellTypes(merged)[1])
			.toEqual([TABLE_CELL_NAME, TABLE_CELL_NAME, TABLE_CELL_NAME])
		expect
			.soft(merged.content?.map((row) => row.attrs?.uid as unknown))
			.toEqual(["h", "new", "api", "checkout", "search"])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("pairs an old column with only the new column sharing most of its cells", ({
		expect,
	}) => {
		const merge = mergeStub()
		const copied = tableJSON(
			["h", "api"],
			["service", "copy"],
			[
				["Service", "Service"],
				["api-gateway", "api-gateway"],
			],
		)
		// the copy shares one cell uid with the service column
		setCellUid(copied, 1, 1, "service-api")
		const before = tableJSON(
			["h", "api"],
			["service"],
			[["Service"], ["api-gateway"]],
		)

		const merged = mergeTable(before, copied, DEFAULT_MERGE_OPTIONS, merge)

		expect.soft(shape(merged)).toEqual([
			["=Service", "+Service"],
			["=api-gateway", "+api-gateway"],
		])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("treats a body row without a uid as removed and added", ({ expect }) => {
		const merge = mergeStub()
		const before = original()
		const after = original()
		for (const table of [before, after]) {
			const row = table.content?.[3]
			if (row) {
				row.attrs = { uid: null }
			}
		}

		const merged = mergeTable(before, after, DEFAULT_MERGE_OPTIONS, merge)

		expect.soft(shape(merged).slice(3)).toEqual([
			["+search", "+Discovery", "+99.5%"],
			["-search", "-Discovery", "-99.5%"],
		])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("fills a cell missing from one side as added or removed", ({ expect }) => {
		const merge = mergeStub()
		const before = original()
		const after = original()
		before.content?.[1]?.content?.pop()
		after.content?.[2]?.content?.pop()

		const merged = mergeTable(before, after, DEFAULT_MERGE_OPTIONS, merge)

		expect
			.soft(shape(merged)[1])
			.toEqual(["=api-gateway", "=Platform", "+99.95%"])
		expect.soft(shape(merged)[2]).toEqual(["=checkout", "=Payments", "-99.9%"])
		expect.soft(merge).not.toHaveBeenCalled()
	})

	it("reads a table without rows as having no columns", ({ expect }) => {
		const merge = mergeStub()
		const merged = mergeTable(
			{ ...original(), content: [] },
			original(),
			DEFAULT_MERGE_OPTIONS,
			merge,
		)

		expect.soft(shape(merged)[0]).toEqual(["+Service", "+Team", "+SLO"])
		expect.soft(merge).not.toHaveBeenCalled()
	})
})

function original(): JSONContent {
	return tableJSON(ROWS, COLUMNS, TEXTS)
}

// mergeStub stands in for the paragraph diff, so a modified cell shows
// what it was handed
function mergeStub() {
	return vi.fn((_original: JSONContent[], _modified: JSONContent[]) => [
		{ type: "paragraph", content: [{ type: "text", text: "merged" }] },
	])
}

function paragraphText(paragraphs: JSONContent[]): string[] {
	return paragraphs.map((paragraph) =>
		(paragraph.content ?? []).map((node) => node.text ?? "").join(""),
	)
}

// shape writes each merged cell as its status sign and its text
function shape(table: JSONContent): string[][] {
	return (table.content ?? []).map((row) =>
		(row.content ?? []).map((cell) => {
			const status = STATUS_SIGNS[cell.attrs?.diffStatus as string] ?? "?"
			return status + paragraphText(cell.content ?? []).join("")
		}),
	)
}

function cellTypes(table: JSONContent): string[][] {
	return (table.content ?? []).map((row) =>
		(row.content ?? []).map((cell) => cell.type ?? ""),
	)
}

function setCellUid(
	table: JSONContent,
	row: number,
	column: number,
	uid: string,
) {
	const cell = table.content?.[row]?.content?.[column]
	if (cell) {
		cell.attrs = { ...cell.attrs, uid: uid }
	}
}
