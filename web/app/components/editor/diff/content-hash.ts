import type { JSONContent } from "@tiptap/core"
import { COMMENT_MARK_NAME } from "~/components/editor/mark-names"
import { NODE_COMMENT_ID_ATTR } from "~/components/editor/attribute-names"
import { SIMULATION_ACTIVE_ATTR } from "~/components/editor/blocks/metrics/simulation"
import { GRID_PLACE_ATTRS, gridItemOf } from "@oxynote/common/grid"
import { GRID_ITEM_NAMES } from "~/components/editor/blocks/grid/utils"
import { fnv1a } from "~/utils/hash"
import { METRIC_BLOCK_NAME } from "~/components/editor/blocks/node-names"
export interface HashOptions {
	/** mark types to strip before hashing (e.g. ['comment']) */
	excludeMarks?: string[]
	/** node attribute keys to strip before hashing (e.g. ['nodeCommentId']) */
	excludeAttributes?: string[]
}

const DEFAULT_OPTIONS: HashOptions = {
	excludeMarks: [COMMENT_MARK_NAME],
	excludeAttributes: [NODE_COMMENT_ID_ATTR, SIMULATION_ACTIVE_ATTR],
}

// comparableGridAttrs returns a grid block's attributes in the form that
// the diff compares. It drops the places. It also gives the size in columns
// and rows, because an older block stores its width as a name.
export function comparableGridAttrs(
	attrs: Record<string, unknown>,
): Record<string, unknown> {
	const { w, h } = gridItemOf(attrs)
	const compared: Record<string, unknown> = { ...attrs, width: w, height: h }

	for (const key of GRID_PLACE_ATTRS) {
		delete compared[key]
	}

	return compared
}
// comparableMetricAttrs normalizes missing or null legendFormat values in
// metric queries to "" so older blocks hash identically to rebuilt ones.
function comparableMetricAttrs(
	attrs: Record<string, unknown>,
): Record<string, unknown> {
	if (!Array.isArray(attrs.queries)) {
		return { ...attrs }
	}

	const queries: unknown[] = attrs.queries

	return {
		...attrs,
		queries: queries.map((item) => {
			if (
				item !== null &&
				typeof item === "object" &&
				!Array.isArray(item) &&
				(item as Record<string, unknown>).legendFormat == null
			) {
				return { ...(item as Record<string, unknown>), legendFormat: "" }
			}
			return item
		}),
	}
}

/**
 * strip comment-related marks and attributes from a node tree so they
 * don't produce false positives in the diff. also merges adjacent text
 * nodes that become identical after mark stripping.
 */
function stripExcluded(node: JSONContent, options: HashOptions): JSONContent {
	const { excludeMarks = [], excludeAttributes = [] } = options
	const result: JSONContent = { ...node }

	// strip excluded attributes. A grid block is compared by its size in
	// columns and rows, not by its cells. The change count compares it the
	// same way.
	if (result.attrs) {
		const attrs =
			result.type === METRIC_BLOCK_NAME
				? comparableMetricAttrs(comparableGridAttrs(result.attrs))
				: result.type && GRID_ITEM_NAMES.has(result.type)
					? comparableGridAttrs(result.attrs)
					: { ...result.attrs }
		for (const key of excludeAttributes) {
			delete attrs[key]
		}
		result.attrs = attrs
	}

	// strip excluded marks
	if (result.marks) {
		result.marks = result.marks.filter((m) => !excludeMarks.includes(m.type))
		if (result.marks.length === 0) {
			delete result.marks
		}
	}

	// recurse into children and merge adjacent text nodes
	if (result.content) {
		const stripped = result.content.map((child) =>
			stripExcluded(child, options),
		)
		result.content = mergeAdjacentTextNodes(stripped)
	}

	return result
}

/**
 * merge consecutive text nodes that have identical marks (or no marks).
 * this prevents false diffs caused by comment mark boundaries splitting
 * text into multiple nodes.
 */
function mergeAdjacentTextNodes(nodes: JSONContent[]): JSONContent[] {
	if (nodes.length <= 1) {
		return nodes
	}

	const merged: JSONContent[] = nodes.slice(0, 1)
	for (const curr of nodes.slice(1)) {
		const prev = merged[merged.length - 1]

		if (
			prev?.type === "text" &&
			curr.type === "text" &&
			marksEqual(prev.marks, curr.marks)
		) {
			merged[merged.length - 1] = {
				...prev,
				text: (prev.text ?? "") + (curr.text ?? ""),
			}
		} else {
			merged.push(curr)
		}
	}

	return merged
}

function marksEqual(a: JSONContent["marks"], b: JSONContent["marks"]): boolean {
	if (!a?.length && !b?.length) {
		return true
	}

	if (!a?.length || !b?.length) {
		return false
	}

	if (a.length !== b.length) {
		return false
	}

	return jsonStableStringify(a) === jsonStableStringify(b)
}

/**
 * compute a content hash for a top-level block node. the hash is based
 * on the node's JSON representation after stripping excluded marks and
 * attributes, so that comment metadata doesn't cause false diffs.
 */
export function hashBlockContent(
	node: JSONContent,
	options: HashOptions = DEFAULT_OPTIONS,
): string {
	const stripped = stripExcluded(node, options)
	return fnv1a(jsonStableStringify(stripped)).toString(16)
}
