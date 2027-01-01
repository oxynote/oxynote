import type { JSONContent } from "@tiptap/core"
import type { Node as PMNode } from "@tiptap/pm/model"
import {
	DIFF_TEXT_ADDED_MARK_NAME,
	DIFF_TEXT_REMOVED_MARK_NAME,
} from "~/components/editor/mark-names"

export enum DiffStatus {
	Unchanged = "unchanged",
	Added = "added",
	Removed = "removed",
	Modified = "modified",
}

interface PositionMapEntry {
	source: "original" | "modified"
	blockIndex: number
	/** start position (in the merged ProseMirror doc, 0-based from doc start) */
	startPos: number
	/** node size including open/close tokens */
	nodeSize: number
	diffStatus: DiffStatus
	/** block uid from the source document (null if absent) */
	uid: string | null
}

export type PositionMap = PositionMapEntry[]

/**
 * build a position map from the merged document's top-level nodes.
 * each entry records the origin, block index in the original
 * document, and the position range in the merged editor.
 *
 * positions are estimated from the JSON structure: each top-level node
 * contributes 1 (open token) + content size + 1 (close token). the doc
 * node itself adds 1 opening token offset.
 *
 * note: for exact ProseMirror positions, rebuild this from the actual
 * editor doc after setContent. this JSON-based version is a close
 * approximation useful for mapping.
 */
export function buildPositionMap(mergedDoc: JSONContent): PositionMap {
	const entries: PositionMap = []
	const blocks = mergedDoc.content ?? []

	let pos = 0

	for (const block of blocks) {
		const attrs = block.attrs ?? {}
		const diffStatus = (attrs.diffStatus ?? DiffStatus.Unchanged) as DiffStatus
		const modifiedIndex = (attrs.modifiedIndex ?? null) as number | null
		const originalIndex = (attrs.originalIndex ?? null) as number | null

		let source: "original" | "modified"
		let blockIndex: number

		if (diffStatus === DiffStatus.Removed) {
			source = "original"
			blockIndex = originalIndex ?? 0
		} else {
			source = "modified"
			blockIndex = modifiedIndex ?? 0
		}

		// estimate node size: open + close tokens (2) + content
		const nodeSize = estimateNodeSize(block)

		entries.push({
			source,
			blockIndex,
			startPos: pos,
			nodeSize,
			diffStatus,
			uid: (attrs.uid ?? null) as string | null,
		})

		pos += nodeSize
	}

	return entries
}

/** rough size estimate for a JSON node (open + close + inline content) */
function estimateNodeSize(node: JSONContent): number {
	if (!node.content || node.content.length === 0) {
		// leaf or empty node: open + close
		return 2
	}

	let size = 2 // open + close tokens for this node
	for (const child of node.content) {
		if (child.type === "text") {
			size += (child.text ?? "").length
		} else {
			size += estimateNodeSize(child)
		}
	}
	return size
}

/**
 * build a position map from the actual ProseMirror document after
 * setContent. this uses real node sizes and positions instead of
 * JSON estimates, ensuring accurate position mapping between the
 * diff editor and the source documents.
 */
export function buildPositionMapFromDoc(doc: PMNode): PositionMap {
	const entries: PositionMap = []

	doc.forEach((node, offset) => {
		const pos = offset
		const attrs = node.attrs
		const diffStatus = (attrs.diffStatus ?? DiffStatus.Unchanged) as DiffStatus
		const modifiedIndex = (attrs.modifiedIndex ?? null) as number | null
		const originalIndex = (attrs.originalIndex ?? null) as number | null

		let source: "original" | "modified"
		let blockIndex: number

		if (diffStatus === DiffStatus.Removed) {
			source = "original"
			blockIndex = originalIndex ?? 0
		} else {
			source = "modified"
			blockIndex = modifiedIndex ?? 0
		}

		entries.push({
			source,
			blockIndex,
			startPos: pos,
			nodeSize: node.nodeSize,
			diffStatus,
			uid: (attrs.uid ?? null) as string | null,
		})
	})

	return entries
}

// a run of text with one diff status inside one textblock
export interface TextSegment {
	status: DiffStatus.Unchanged | DiffStatus.Added | DiffStatus.Removed
	from: number
	to: number
	// the textblock that holds the text, and its position
	block: PMNode
	blockPos: number
}

/**
 * split the text of a range into segments by diff status. a change can sit
 * at any depth: lists and other transparent wrappers carry no status, and a
 * modified block can hold removed blocks. So the status of a text is its
 * inline diff mark, or else the status of the nearest block that has one.
 */
export function segmentTextByDiffStatus(
	doc: PMNode,
	from: number,
	to: number,
): TextSegment[] {
	const segments: TextSegment[] = []

	doc.nodesBetween(from, to, (block, blockPos) => {
		if (!block.isTextblock) {
			return true
		}

		const blockStatus = nearestDiffStatus(doc, blockPos)

		block.forEach((child, offset) => {
			const childPos = blockPos + 1 + offset
			const segFrom = Math.max(from, childPos)
			const segTo = Math.min(to, childPos + child.nodeSize)
			if (!child.isText || segFrom >= segTo) {
				return
			}

			const status = textDiffStatus(child, blockStatus)
			const last = segments.at(-1)
			if (last?.to === segFrom && last.status === status) {
				last.to = segTo
			} else {
				segments.push({
					status: status,
					from: segFrom,
					to: segTo,
					block: block,
					blockPos: blockPos,
				})
			}
		})

		return false
	})

	return segments
}

function textDiffStatus(
	text: PMNode,
	blockStatus: DiffStatus | null,
): TextSegment["status"] {
	const marks = text.marks.map((mark) => mark.type.name)

	if (
		blockStatus === DiffStatus.Removed ||
		marks.includes(DIFF_TEXT_REMOVED_MARK_NAME)
	) {
		return DiffStatus.Removed
	}

	if (
		blockStatus === DiffStatus.Added ||
		marks.includes(DIFF_TEXT_ADDED_MARK_NAME)
	) {
		return DiffStatus.Added
	}

	return DiffStatus.Unchanged
}

// the status of the block at the position, or of its nearest ancestor that
// has one
function nearestDiffStatus(doc: PMNode, pos: number): DiffStatus | null {
	const $inside = doc.resolve(pos + 1)

	for (let depth = $inside.depth; depth > 0; depth--) {
		const status = $inside.node(depth).attrs.diffStatus as DiffStatus | null
		if (status) {
			return status
		}
	}

	return null
}
