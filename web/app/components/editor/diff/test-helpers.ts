import type { JSONContent } from "@tiptap/core"
import Blockquote from "@tiptap/extension-blockquote"
import Heading from "@tiptap/extension-heading"
import HorizontalRule from "@tiptap/extension-horizontal-rule"
import {
	BulletList,
	ListItem,
	OrderedList,
	TaskItem,
	TaskList,
} from "@tiptap/extension-list"
import Paragraph from "@tiptap/extension-paragraph"
import {
	BLOCK_GRID_NAME,
	CALLOUT_BLOCK_NAME,
	CODE_BLOCK_NAME,
	CODE_BLOCK_TITLE_NAME,
	FIGMA_BLOCK_NAME,
	FILE_BLOCK_NAME,
	IMAGE_BLOCK_NAME,
	LOG_BLOCK_NAME,
	MERMAID_BLOCK_NAME,
	METRIC_BLOCK_NAME,
	SPLIT_DOCUMENTATION_LEFT_SIDE_NAME,
	SPLIT_DOCUMENTATION_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_HEADER_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_TITLE_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_TYPE_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_NAME,
	SPLIT_DOCUMENTATION_PARAMETER_LIST_NAME,
	SPLIT_DOCUMENTATION_RIGHT_SIDE_NAME,
	TITLED_CODE_BLOCK_NAME,
} from "../blocks/node-names"
import { tableJSON } from "../blocks/table/test-helpers"

// a place in a document that holds text. build puts one line of text
// there and gives every node the same uid each time, as an edit does.
interface TextPlace {
	name: string
	build: (text: string) => JSONContent[]
}

// a part of a document that a branch can remove or add. build returns the
// blocks with the part or without it.
interface DocumentPart {
	name: string
	build: (present: boolean) => JSONContent[]
	// the uid of the part, for a part that takes a block comment
	uid?: string
	// some text of the part, for a part that holds text
	text?: string
}

// every kind of text a document can hold. A new block with text gets a
// row here.
export const TEXT_PLACES: TextPlace[] = [
	{ name: "a paragraph", build: (text) => [paragraph("p", text)] },
	{ name: "a heading", build: (text) => [heading("h", text)] },
	{
		name: "a blockquote",
		build: (text) => [
			block(Blockquote.name, "quote", [paragraph("quote-p", text)]),
		],
	},
	{
		name: "a bulleted list",
		build: (text) => [list(BulletList.name, [item("item", text)])],
	},
	{
		name: "a numbered list",
		build: (text) => [list(OrderedList.name, [item("item", text)])],
	},
	{
		name: "a task list",
		build: (text) => [list(TaskList.name, [task("task", text)])],
	},
	{
		name: "a nested list",
		build: (text) => [
			list(BulletList.name, [
				item("outer", "outer item", [
					list(OrderedList.name, [item("inner", text)], "inner-list"),
				]),
			]),
		],
	},
	{
		name: "a callout",
		build: (text) => [
			block(CALLOUT_BLOCK_NAME, "callout", [paragraph("callout-p", text)]),
		],
	},
	{
		name: "a list in a callout",
		build: (text) => [
			block(CALLOUT_BLOCK_NAME, "callout", [
				list(BulletList.name, [item("item", text)]),
			]),
		],
	},
	{
		name: "a table header",
		build: (text) => [table(["head", "row"], ["a", "b"], { "a-head": text })],
	},
	{
		name: "a table cell",
		build: (text) => [table(["head", "row"], ["a", "b"], { "b-row": text })],
	},
	{
		name: "a code block",
		build: (text) => [block(CODE_BLOCK_NAME, "code", text)],
	},
	{
		name: "a mermaid block",
		build: (text) => [block(MERMAID_BLOCK_NAME, "mermaid", text)],
	},
	{
		name: "a split block's heading",
		build: (text) => [split({ heading: text })],
	},
	{
		name: "a split block's description",
		build: (text) => [split({ description: text })],
	},
	{
		name: "a parameter list's title",
		build: (text) => [split({ listTitle: text })],
	},
	{
		name: "a parameter's name",
		build: (text) => [split({ parameters: [parameter("param", text)] })],
	},
	{
		name: "a parameter's type",
		build: (text) => [
			split({ parameters: [parameter("param", "limit", text)] }),
		],
	},
	{
		name: "a parameter's description",
		build: (text) => [
			split({ parameters: [parameter("param", "limit", "int", text)] }),
		],
	},
	{
		name: "a titled code block's title",
		build: (text) => [split({ code: [titledCode("example", text)] })],
	},
	{
		name: "a titled code block's code",
		build: (text) => [
			split({ code: [titledCode("example", "Request", text)] }),
		],
	},
]

// every kind of block a branch can remove or add, whole or out of a block
// that stays. A new block gets a row here.
export const DOCUMENT_PARTS: DocumentPart[] = [
	// a whole block of each kind that holds text
	...[
		{ place: "a paragraph", uid: "p" },
		{ place: "a heading", uid: "h" },
		{ place: "a blockquote", uid: "quote" },
		{ place: "a bulleted list", uid: "item" },
		{ place: "a numbered list", uid: "item" },
		{ place: "a task list", uid: "task" },
		{ place: "a nested list", uid: "inner" },
		{ place: "a callout", uid: "callout" },
		{ place: "a table cell", uid: "table" },
		{ place: "a code block", uid: "code" },
		{ place: "a mermaid block", uid: "mermaid" },
		{ place: "a split block's description", uid: "split" },
	].map(({ place, uid }) => ({
		name: `all of ${place}`,
		build: (present: boolean) => (present ? textPlace(place, "part text") : []),
		uid: uid,
		text: "part text",
	})),
	// whole blocks without text
	...[
		{ name: "a divider", type: HorizontalRule.name },
		{ name: "an image", type: IMAGE_BLOCK_NAME },
		{ name: "a file", type: FILE_BLOCK_NAME },
		{ name: "a figma block", type: FIGMA_BLOCK_NAME },
	].map(({ name, type }) => ({
		name: name,
		build: (present: boolean) => (present ? [block(type, "atom")] : []),
		uid: "atom",
	})),
	// parts of a block that stays
	{
		name: "a paragraph of a blockquote",
		build: (present) => [
			block(Blockquote.name, "quote", [
				paragraph("kept", "kept line"),
				...when(present, paragraph("part", "part text")),
			]),
		],
		uid: "part",
		text: "part text",
	},
	{
		name: "a paragraph of a callout",
		build: (present) => [
			block(CALLOUT_BLOCK_NAME, "callout", [
				paragraph("kept", "kept line"),
				...when(present, paragraph("part", "part text")),
			]),
		],
		uid: "part",
		text: "part text",
	},
	{
		name: "a bulleted list item",
		build: (present) => [
			list(BulletList.name, [
				item("kept", "kept item"),
				...when(present, item("part", "part text")),
			]),
		],
		uid: "part",
		text: "part text",
	},
	{
		name: "a numbered list item",
		build: (present) => [
			list(OrderedList.name, [
				...when(present, item("part", "part text")),
				item("kept", "kept item"),
			]),
		],
		uid: "part",
		text: "part text",
	},
	{
		name: "a task",
		build: (present) => [
			list(TaskList.name, [
				task("kept", "kept task"),
				...when(present, task("part", "part text")),
			]),
		],
		uid: "part",
		text: "part text",
	},
	{
		name: "a nested list item",
		build: (present) => [
			list(BulletList.name, [
				item("outer", "outer item", [
					list(
						BulletList.name,
						[
							item("kept", "kept item"),
							...when(present, item("part", "part text")),
						],
						"inner-list",
					),
				]),
			]),
		],
		uid: "part",
		text: "part text",
	},
	{
		name: "a table row",
		build: (present) => [
			table(["head", ...when(present, "part"), "row"], ["a", "b"], {
				"a-part": "part text",
			}),
		],
		text: "part text",
	},
	{
		name: "a table column",
		build: (present) => [
			table(["head", "row"], ["a", ...when(present, "part"), "b"], {
				"part-row": "part text",
			}),
		],
		text: "part text",
	},
	{
		name: "a parameter",
		build: (present) => [
			split({
				parameters: [
					parameter("kept", "limit"),
					...when(present, parameter("part", "part text")),
				],
			}),
		],
		uid: "part",
		text: "part text",
	},
	{
		name: "a titled code block",
		build: (present) => [
			split({
				code: [
					titledCode("kept", "Request"),
					...when(present, titledCode("part", "Response", "part text")),
				],
			}),
		],
		uid: "part",
		text: "part text",
	},
	...[
		{ name: "a metric block", type: METRIC_BLOCK_NAME },
		{ name: "a log block", type: LOG_BLOCK_NAME },
	].map(({ name, type }) => ({
		name: name,
		build: (present: boolean) => [
			block(BLOCK_GRID_NAME, "grid", [
				block(type, "kept"),
				...when(present, block(type, "part")),
			]),
		],
		uid: "part",
	})),
]

function textPlace(name: string, text: string): JSONContent[] {
	const place = TEXT_PLACES.find((candidate) => candidate.name === name)
	if (!place) {
		throw new Error(`no text place named "${name}"`)
	}

	return place.build(text)
}

function when<T>(present: boolean, part: T): T[] {
	return present ? [part] : []
}

function block(
	type: string,
	uid: string,
	content?: string | JSONContent[],
): JSONContent {
	return {
		type: type,
		attrs: { uid: uid },
		content:
			typeof content === "string" ? [{ type: "text", text: content }] : content,
	}
}

export function paragraph(uid: string, text: string): JSONContent {
	return block(Paragraph.name, uid, text)
}

function heading(uid: string, text: string): JSONContent {
	return block(Heading.name, uid, text)
}

function list(type: string, items: JSONContent[], uid = "list"): JSONContent {
	return block(type, uid, items)
}

function item(
	uid: string,
	text: string,
	children: JSONContent[] = [],
): JSONContent {
	return block(ListItem.name, uid, [paragraph(`${uid}-p`, text), ...children])
}

function task(uid: string, text: string): JSONContent {
	return block(TaskItem.name, uid, [paragraph(`${uid}-p`, text)])
}

// the texts are keyed by the column and the row of their cell
function table(
	rows: string[],
	columns: string[],
	texts: Record<string, string>,
): JSONContent {
	return tableJSON(
		rows,
		columns,
		rows.map((row) =>
			columns.map((column) => texts[`${column}-${row}`] ?? `${column} ${row}`),
		),
	)
}

function parameter(
	uid: string,
	name: string,
	type = "string",
	description = "A setting",
): JSONContent {
	return block(SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_NAME, uid, [
		block(
			SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_NAME,
			`${uid}-header`,
			[
				block(
					SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_TITLE_NAME,
					`${uid}-name`,
					name,
				),
				block(
					SPLIT_DOCUMENTATION_PARAMETER_LIST_ITEM_HEADER_TYPE_NAME,
					`${uid}-type`,
					type,
				),
			],
		),
		paragraph(`${uid}-description`, description),
	])
}

function titledCode(
	uid: string,
	title: string,
	code = "GET /items",
): JSONContent {
	return block(TITLED_CODE_BLOCK_NAME, uid, [
		block(CODE_BLOCK_TITLE_NAME, `${uid}-title`, title),
		block(CODE_BLOCK_NAME, `${uid}-code`, code),
	])
}

function split({
	heading: headingText = "Topic",
	description = "About it",
	listTitle = "Options",
	parameters = [parameter("param", "limit")],
	code = [titledCode("example", "Request")],
}: {
	heading?: string
	description?: string
	listTitle?: string
	parameters?: JSONContent[]
	code?: JSONContent[]
}): JSONContent {
	return block(SPLIT_DOCUMENTATION_NAME, "split", [
		block(SPLIT_DOCUMENTATION_LEFT_SIDE_NAME, "split-left", [
			heading("split-heading", headingText),
			paragraph("split-description", description),
			block(SPLIT_DOCUMENTATION_PARAMETER_LIST_NAME, "split-params", [
				block(
					SPLIT_DOCUMENTATION_PARAMETER_LIST_HEADER_NAME,
					"split-params-title",
					listTitle,
				),
				...parameters,
			]),
		]),
		block(SPLIT_DOCUMENTATION_RIGHT_SIDE_NAME, "split-right", code),
	])
}
