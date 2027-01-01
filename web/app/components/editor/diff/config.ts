import {
	CALLOUT_BLOCK_NAME,
	FILE_BLOCK_NAME,
	IMAGE_BLOCK_NAME,
	MERMAID_BLOCK_NAME,
	BLOCK_GRID_NAME,
	LEGACY_METRIC_GRID_NAME,
	TITLED_CODE_BLOCK_NAME,
	SPLIT_DOCUMENTATION_NAME,
	SPLIT_DOCUMENTATION_LEFT_SIDE_NAME,
	SPLIT_DOCUMENTATION_RIGHT_SIDE_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_NAME,
	TABLE_CELL_NAME,
	TABLE_HEADER_NAME,
} from "~/components/editor/blocks/node-names"
import Blockquote from "@tiptap/extension-blockquote"
import Paragraph from "@tiptap/extension-paragraph"
import { COMMENT_MARK_NAME } from "~/components/editor/mark-names"
import { NODE_COMMENT_ID_ATTR } from "~/components/editor/attribute-names"
import { SIMULATION_ACTIVE_ATTR } from "~/components/editor/blocks/metrics/simulation"
import {
	BulletList,
	OrderedList,
	TaskList,
	ListItem,
	TaskItem,
} from "@tiptap/extension-list"
import type { MergeOptions } from "./compute-merged-document"
import type { OverlayPadding } from "./diff-decorations"

/**
 * node types that handle diff styling inside their node-view component
 * rather than via ProseMirror decorations on the root element.
 */
export const SELF_DECORATED_TYPES = new Set<string>([
	IMAGE_BLOCK_NAME,
	FILE_BLOCK_NAME,
])

// node types whose added and removed lines are drawn as text, never as
// a whole block. A block tint reaches a little past its line, and these
// nodes stack their lines with no gap, so the tints of two changed lines
// would overlap. So the text of such a line is tinted the way added or
// removed words are. A line with no text gets a tinted space instead.
export const TEXT_LINE_PARENTS = new Set<string>([
	TABLE_CELL_NAME,
	TABLE_HEADER_NAME,
])

// node types that receive a modifiedTextContent attribute during
// inline diff expansion. this lets their node-view components
// render the modified-only text (e.g. a mermaid preview) while
// the merged content keeps both added and removed marks for the
// inline diff view.
export const MODIFIED_TEXT_CONTENT_TYPES = new Set<string>([MERMAID_BLOCK_NAME])

export const DEFAULT_MERGE_OPTIONS: MergeOptions = {
	excludeMarks: [COMMENT_MARK_NAME],
	excludeAttributes: [NODE_COMMENT_ID_ATTR, SIMULATION_ACTIVE_ATTR],
	useUidMatching: true,
	uidAttribute: "uid",
	unwrapTypes: [
		Blockquote.name,
		CALLOUT_BLOCK_NAME,
		SPLIT_DOCUMENTATION_NAME,
		SPLIT_DOCUMENTATION_LEFT_SIDE_NAME,
		SPLIT_DOCUMENTATION_RIGHT_SIDE_NAME,
		SPLIT_DOCUMENTATION_PARAMETER_LIST_NAME,
		SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_NAME,
		SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_NAME,
		ListItem.name,
		TaskItem.name,
	],
	transparentTypes: [
		BLOCK_GRID_NAME,
		// legacy: documents may still hold metricGrid
		LEGACY_METRIC_GRID_NAME,
		BulletList.name,
		OrderedList.name,
		TaskList.name,
		TITLED_CODE_BLOCK_NAME,
	],
}

/**
 * node types that need an overlay widget instead of a simple class
 * decoration, because their visual indicators (bullets, numbers,
 * checkboxes) sit outside the node's padding box.
 */
export const OVERLAY_NODES = new Map<string, OverlayPadding>([
	[
		Paragraph.name,
		{ left: "0.2em", top: "0.2em", bottom: "0.2em", right: "0.2em" },
	],
	[
		ListItem.name,
		{ left: "1.825em", top: "0.2em", bottom: "0.2em", right: "0.2em" },
	],
	[
		TaskItem.name,
		{ left: "0.16em", top: "0.23em", bottom: "0.05em", right: "0.16em" },
	],
	[
		SPLIT_DOCUMENTATION_NAME,
		{ left: "0.2em", top: "0.3em", bottom: "0.3em", right: "0.2em" },
	],
	[
		SPLIT_DOCUMENTATION_PARAMETER_LIST_NAME,
		{ left: "0.2em", top: "0.2em", bottom: "0.2em", right: "0.2em" },
	],
	[
		SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_NAME,
		{ left: "0.2em", top: "0.2em", bottom: "0.2em", right: "0.2em" },
	],
])
