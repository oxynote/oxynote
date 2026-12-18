import type { JSONContent } from "@tiptap/core"
import Paragraph from "@tiptap/extension-paragraph"
import { hashBlockContent, type HashOptions } from "./content-hash"
import { lcs } from "./lcs"
import { DiffStatus } from "./position-map"
import {
	TABLE_CELL_NAME,
	TABLE_HEADER_NAME,
	TABLE_ROW_NAME,
} from "~/components/editor/blocks/node-names"

// one row or one column of the merged table. A kept line has a place on
// both sides. A moved line shows twice, removed where it was and added
// where it is now.
interface Line {
	status: DiffStatus.Unchanged | DiffStatus.Added | DiffStatus.Removed
	old: number | null
	new: number | null
}

// mergeContent diffs the paragraphs of a cell that both sides kept
type MergeContent = (
	original: JSONContent[],
	modified: JSONContent[],
) => JSONContent[]

// mergeTable builds the table that the diff editor draws for a modified table.
// Rows are matched by their uid. A column has no node of its own, so
// columns are matched by the uids of their cells. A row or column that
// changed its order counts as moved. Where a row and a column cross,
// removed wins over added, and only a cell whose row and column were both
// kept gets text marks. A line such a cell gained or lost keeps its added
// or removed status, and the diff decorations draw it as text too (see
// TEXT_LINE_PARENTS).
export function mergeTable(
	original: JSONContent,
	modified: JSONContent,
	options: HashOptions,
	mergeContent: MergeContent,
): JSONContent {
	const oldRows = original.content ?? []
	const newRows = modified.content ?? []
	const rows = mergeLines(
		oldRows.length,
		newRows.length,
		matchRows(oldRows, newRows),
	)
	const columns = mergeLines(
		columnCount(oldRows),
		columnCount(newRows),
		matchColumns(oldRows, newRows),
	)

	function mergeCell(row: Line, column: Line): JSONContent {
		// the header row is matched by its place, so it is never moved
		const type =
			row.old === 0 || row.new === 0 ? TABLE_HEADER_NAME : TABLE_CELL_NAME
		const old = cellAt(oldRows, row.old, column.old)
		const cur = cellAt(newRows, row.new, column.new)

		if (
			row.status === DiffStatus.Removed ||
			column.status === DiffStatus.Removed
		) {
			return cell(type, old, DiffStatus.Removed)
		}

		if (row.status === DiffStatus.Added || column.status === DiffStatus.Added) {
			return cell(type, cur, DiffStatus.Added)
		}

		if (!old || !cur) {
			return cell(type, cur ?? old, cur ? DiffStatus.Added : DiffStatus.Removed)
		}

		if (hashBlockContent(old, options) === hashBlockContent(cur, options)) {
			return cell(type, cur, DiffStatus.Unchanged)
		}

		const modified = cell(type, cur, DiffStatus.Modified)

		return {
			...modified,
			// a header cell whose column changed its alignment keeps the old
			// cell, so the table can show the change
			attrs: {
				...modified.attrs,
				oldNode:
					type === TABLE_HEADER_NAME &&
					(old.attrs?.align ?? null) !== (cur.attrs?.align ?? null)
						? old
						: null,
			},
			content: mergeContent(old.content ?? [], cur.content ?? []),
		}
	}

	return {
		...modified,
		attrs: { ...modified.attrs, oldNode: null },
		content: rows.map((row) => ({
			type: TABLE_ROW_NAME,
			attrs: {
				...(row.new === null ? oldRows[row.old ?? 0] : newRows[row.new])?.attrs,
			},
			content: columns.map((column) => mergeCell(row, column)),
		})),
	}
}

// matchRows pairs each new row with its old row, keyed by the new index.
// The header rows pair by their place, the body rows by their uid.
function matchRows(
	oldRows: JSONContent[],
	newRows: JSONContent[],
): Map<number, number> {
	const pairs = new Map<number, number>()
	const oldByUid = new Map<string, number>()

	if (oldRows.length > 0 && newRows.length > 0) {
		pairs.set(0, 0)
	}

	for (const [index, row] of oldRows.entries()) {
		const uid = row.attrs?.uid as string | null | undefined
		if (index > 0 && uid) {
			oldByUid.set(uid, index)
		}
	}

	for (const [index, row] of newRows.entries()) {
		const uid = row.attrs?.uid as string | null | undefined
		const old = uid ? oldByUid.get(uid) : undefined
		if (index > 0 && uid && old !== undefined) {
			pairs.set(index, old)
			oldByUid.delete(uid)
		}
	}

	return pairs
}

// matchColumns pairs each new column with the old column that shares the
// most cell uids with it, keyed by the new index. The pairs with the most
// shared cells are settled first, so each old column pairs only once.
function matchColumns(
	oldRows: JSONContent[],
	newRows: JSONContent[],
): Map<number, number> {
	const oldColumnByUid = new Map<string, number>()
	const sharedCells = new Map<
		string,
		{ new: number; old: number; count: number }
	>()

	for (const row of oldRows) {
		for (const [index, cell] of (row.content ?? []).entries()) {
			const uid = cell.attrs?.uid as string | null | undefined
			if (uid) {
				oldColumnByUid.set(uid, index)
			}
		}
	}

	for (const row of newRows) {
		for (const [index, cell] of (row.content ?? []).entries()) {
			const old = oldColumnByUid.get(
				(cell.attrs?.uid as string | null | undefined) ?? "",
			)
			if (old === undefined) {
				continue
			}

			const key = `${String(index)}:${String(old)}`
			const shared = sharedCells.get(key) ?? { new: index, old: old, count: 0 }
			shared.count++
			sharedCells.set(key, shared)
		}
	}

	const pairs = new Map<number, number>()
	const taken = new Set<number>()
	// an old column pairs with only one new column. When two new columns
	// share cells with it, the one that shares more cells gets it.
	const ranked = [...sharedCells.values()].sort(
		(a, b) => b.count - a.count || a.new - b.new,
	)

	for (const shared of ranked) {
		if (!pairs.has(shared.new) && !taken.has(shared.old)) {
			pairs.set(shared.new, shared.old)
			taken.add(shared.old)
		}
	}

	return pairs
}

// mergeLines lays out the rows or the columns of the merged table in the
// new order, with each removed line placed before the first kept line that
// followed it on the old side. Of the pairs, the longest run that kept its
// order stays kept. The others moved, so each becomes a removed and an
// added line.
function mergeLines(
	oldCount: number,
	newCount: number,
	pairs: Map<number, number>,
): Line[] {
	const ordered = [...pairs.entries()].sort((a, b) => a[0] - b[0])
	const oldIndexes = ordered.map(([, old]) => old)
	const kept = new Map<number, number>()

	for (const [index] of lcs(
		oldIndexes,
		[...oldIndexes].sort((a, b) => a - b),
	)) {
		const pair = ordered[index]
		if (pair) {
			kept.set(pair[0], pair[1])
		}
	}

	const keptOld = new Set(kept.values())
	const removed = Array.from({ length: oldCount }, (_, index) => index).filter(
		(index) => !keptOld.has(index),
	)
	const lines: Line[] = []

	function placeRemovedBefore(limit: number) {
		const count = removed.findIndex((index) => index >= limit)
		for (const index of removed.splice(
			0,
			count === -1 ? removed.length : count,
		)) {
			lines.push({ status: DiffStatus.Removed, old: index, new: null })
		}
	}

	for (let index = 0; index < newCount; index++) {
		const old = kept.get(index)
		if (old === undefined) {
			lines.push({ status: DiffStatus.Added, old: null, new: index })
			continue
		}

		placeRemovedBefore(old)
		lines.push({ status: DiffStatus.Unchanged, old: old, new: index })
	}

	placeRemovedBefore(oldCount)

	return lines
}

function columnCount(rows: JSONContent[]): number {
	return rows[0]?.content?.length ?? 0
}

function cellAt(
	rows: JSONContent[],
	row: number | null,
	column: number | null,
): JSONContent | undefined {
	if (row === null || column === null) {
		return undefined
	}

	return rows[row]?.content?.[column]
}

// cell copies a source cell into the merged table under the given type and
// status. A cell with no source, such as one of a new column in a removed
// row, is an empty one.
function cell(
	type: string,
	source: JSONContent | undefined,
	status: DiffStatus,
): JSONContent {
	return {
		type: type,
		attrs: { ...source?.attrs, diffStatus: status },
		content: source?.content ?? [{ type: Paragraph.name }],
	}
}
