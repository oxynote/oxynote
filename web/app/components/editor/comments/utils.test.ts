import { getSchema, type JSONContent } from "@tiptap/core"
import { describe, it, vi } from "vitest"
import {
	CommentExtensions,
	createPendingCommentId,
	deleteCommentFromEditor,
	deletePendingCommentData,
	getCommentAnchor,
	isPendingCommentId,
	pendingCommentBelongsToActiveUser,
	trimCommentContent,
} from "./utils"
import {
	CODE_BLOCK_NAME,
	FILE_BLOCK_NAME,
	IMAGE_BLOCK_NAME,
} from "../blocks/node-names"
import { CommentMark } from "./comment-mark"
import { DiffTextRemovedMark } from "../diff/diff-text-marks"
import { NodeComment } from "./node-comment-extension"
import { COMMENT_MARK_NAME, DIFF_TEXT_REMOVED_MARK_NAME } from "../mark-names"
import { DIFF_COMMENT_TX_META } from "../diff/diff-content-lock"
import {
	commented,
	commentShape,
	doc,
	makeEditor,
	nodeCommentShape,
	paragraph,
	text,
} from "./test-helpers"

describe("createPendingCommentId", () => {
	it("returns ids in the pending-<userId>-<counter> format", ({ expect }) => {
		expect(createPendingCommentId("u1")).toMatch(/^pending-u1-\d+$/)
	})

	it("returns a different id on every call", ({ expect }) => {
		expect(createPendingCommentId("u1")).not.toBe(createPendingCommentId("u1"))
	})
})

describe("isPendingCommentId", () => {
	it.for([
		{
			name: "accepts a generated pending id",
			id: "pending-u1-1",
			expected: true,
		},
		{ name: "rejects a saved comment id", id: "c123", expected: false },
		{ name: "rejects the bare pending prefix", id: "pending", expected: false },
		{ name: "rejects an empty id", id: "", expected: false },
	])("$name", ({ id, expected }, { expect }) => {
		expect(isPendingCommentId(id)).toBe(expected)
	})
})

describe("pendingCommentBelongsToActiveUser", () => {
	it.for([
		{
			name: "accepts the active user's pending id",
			id: "pending-u1-1",
			userId: "u1",
			expected: true,
		},
		{
			name: "rejects another user's pending id",
			id: "pending-u2-1",
			userId: "u1",
			expected: false,
		},
		{
			name: "rejects a user id that only shares a prefix",
			id: "pending-user12-1",
			userId: "user1",
			expected: false,
		},
		{
			name: "rejects a saved comment id",
			id: "c123",
			userId: "u1",
			expected: false,
		},
	])("$name", ({ id, userId, expected }, { expect }) => {
		expect(pendingCommentBelongsToActiveUser(id, userId)).toBe(expected)
	})
})

describe("CommentExtensions", () => {
	// a comment has no file endpoint of its own to upload into, so the
	// attachment blocks stay out of its schema
	it.for([
		{ name: "file", input: FILE_BLOCK_NAME },
		{ name: "image", input: IMAGE_BLOCK_NAME },
	])(
		"leaves the $name block out of comment editors",
		({ input }, { expect }) => {
			expect(
				CommentExtensions.map((extension) => extension.name),
			).not.toContain(input)
		},
	)
})

describe("deletePendingCommentData", () => {
	it("does nothing for an empty active user id", ({ expect }) => {
		const { editor, dispatched } = makeEditor(
			doc(paragraph(null, commented("marked", "pending-u1-1"))),
		)
		const onDelete = vi.fn()
		deletePendingCommentData(editor, "", onDelete)

		expect(dispatched).toHaveLength(0)
		expect(onDelete).toHaveBeenCalledTimes(0)
	})

	it("removes the active user's pending marks and node comments together", ({
		expect,
	}) => {
		const { editor, dispatched, state } = makeEditor(
			doc(
				paragraph(null, commented("marked", "pending-u1-1")),
				paragraph({ nodeCommentId: "pending-u1-2" }, text("block")),
			),
		)
		const onDelete = vi.fn()
		deletePendingCommentData(editor, "u1", onDelete)

		expect(commentShape(state().doc)).toEqual([
			["marked", null],
			["block", null],
		])
		expect(nodeCommentShape(state().doc)).toEqual([
			["marked", null],
			["block", null],
		])
		expect(dispatched).toHaveLength(2)
		expect(onDelete).toHaveBeenCalledTimes(2)
		expect(onDelete).toHaveBeenCalledWith("pending-u1-1")
		expect(onDelete).toHaveBeenCalledWith("pending-u1-2")
	})

	it("keeps the excluded pending comment in both forms", ({ expect }) => {
		const { editor, state } = makeEditor(
			doc(
				paragraph(null, commented("marked", "pending-u1-1")),
				paragraph({ nodeCommentId: "pending-u1-2" }, text("block")),
			),
		)
		const onDelete = vi.fn()
		deletePendingCommentData(editor, "u1", onDelete, false, "pending-u1-1")

		expect(commentShape(state().doc)).toEqual([
			["marked", "pending-u1-1"],
			["block", null],
		])
		expect(nodeCommentShape(state().doc)).toEqual([
			["marked", null],
			["block", null],
		])
		expect(onDelete).toHaveBeenCalledTimes(1)
		expect(onDelete).toHaveBeenCalledWith("pending-u1-2")
	})
})

describe("deleteCommentFromEditor", () => {
	it("removes only the mark of the given text comment", ({ expect }) => {
		const { editor, dispatched, state } = makeEditor(
			doc(paragraph(null, commented("one", "c1"), commented("two", "c2"))),
		)
		deleteCommentFromEditor(editor, "c1", true)

		expect(commentShape(state().doc)).toEqual([
			["one", null],
			["two", "c2"],
		])
		expect(dispatched).toHaveLength(1)
		expect(dispatched[0]?.getMeta(DIFF_COMMENT_TX_META)).toBeUndefined()
	})

	it("removes the mark from every text node it spans", ({ expect }) => {
		const { editor, state } = makeEditor(
			doc(
				paragraph(null, commented("first", "c1")),
				paragraph(null, commented("second", "c1")),
			),
		)
		deleteCommentFromEditor(editor, "c1", true)

		expect(commentShape(state().doc)).toEqual([
			["first", null],
			["second", null],
		])
	})

	it("clears the node attribute of the given node comment", ({ expect }) => {
		const { editor, state } = makeEditor(
			doc(
				paragraph({ nodeCommentId: "c1" }, text("target")),
				paragraph({ nodeCommentId: "c2" }, text("other")),
			),
		)
		deleteCommentFromEditor(editor, "c1", false)

		expect(nodeCommentShape(state().doc)).toEqual([
			["target", null],
			["other", "c2"],
		])
	})

	it("does not dispatch when the comment is not in the document", ({
		expect,
	}) => {
		const { editor, dispatched } = makeEditor(
			doc(paragraph(null, commented("one", "c1"))),
		)
		deleteCommentFromEditor(editor, "missing", true)

		expect(dispatched).toHaveLength(0)
	})

	it("marks the transaction as a diff comment transaction in the diff editor", ({
		expect,
	}) => {
		const { editor, dispatched, state } = makeEditor(
			doc(paragraph(null, commented("one", "c1"))),
		)
		deleteCommentFromEditor(editor, "c1", true, true)

		expect(commentShape(state().doc)).toEqual([["one", null]])
		expect(dispatched[0]?.getMeta(DIFF_COMMENT_TX_META)).toBe(true)
	})
})

describe("getCommentAnchor", () => {
	const marks = [{ type: COMMENT_MARK_NAME, attrs: { commentId: "c1" } }]

	const renamed: JSONContent[] = [
		{
			type: "text",
			text: "Old",
			marks: [{ type: DIFF_TEXT_REMOVED_MARK_NAME }],
		},
		{ type: "text", text: "New name" },
	]

	const removedMarks = [{ type: DIFF_TEXT_REMOVED_MARK_NAME }, ...marks]

	const heading = (value: string, attrs = {}): JSONContent => ({
		type: "heading",
		attrs: { level: 1, ...attrs },
		content: [{ type: "text", text: value }],
	})

	const commentedPara = (value: string): JSONContent => ({
		type: "paragraph",
		content: [{ type: "text", text: value, marks: marks }],
	})

	const quote = (attrs: object, ...content: JSONContent[]): JSONContent => ({
		type: "blockquote",
		attrs: attrs,
		content: content,
	})

	it.for<{
		name: string
		input: JSONContent[]
		expected: ReturnType<typeof getCommentAnchor>
	}>([
		{
			name: "text under no heading",
			input: [commentedPara("Lead"), heading("Setup")],
			expected: { text: "Lead", blockType: null, section: null },
		},
		{
			name: "text across blocks under a heading",
			input: [
				heading("Setup"),
				quote({}, commentedPara("one"), commentedPara("two")),
				heading("Usage"),
			],
			expected: { text: "one two", blockType: null, section: "Setup" },
		},
		{
			name: "removed and added text in the diff view",
			input: [
				{
					type: "paragraph",
					content: [
						{ type: "text", text: "Old", marks: removedMarks },
						{ type: "text", text: "New", marks: marks },
					],
				},
			],
			expected: { text: "New", blockType: null, section: null },
		},
		{
			name: "only removed text in the diff view",
			input: [
				{
					type: "paragraph",
					content: [{ type: "text", text: "Old", marks: removedMarks }],
				},
			],
			expected: { text: "Old", blockType: null, section: null },
		},
		{
			name: "text of a heading",
			input: [
				{
					type: "heading",
					attrs: { level: 1 },
					content: [
						{ type: "text", text: "Se", marks: marks },
						{ type: "text", text: "tup" },
					],
				},
			],
			expected: { text: "Se", blockType: null, section: "Setup" },
		},
		{
			name: "a block",
			input: [
				heading("Setup"),
				quote({ nodeCommentId: "c1" }, para("one"), para("two")),
				heading("Usage"),
			],
			expected: {
				text: "one two",
				blockType: "blockquote",
				section: "Setup",
			},
		},
		{
			name: "a heading, which is not in its own section",
			input: [para("Lead"), heading("Setup", { nodeCommentId: "c1" })],
			expected: { text: "Setup", blockType: "heading", section: null },
		},
		{
			name: "a changed block under a renamed heading in the diff view",
			input: [
				{ type: "heading", attrs: { level: 1 }, content: renamed },
				quote({ nodeCommentId: "c1" }, para("one"), {
					type: "paragraph",
					content: renamed,
				}),
			],
			expected: {
				text: "one New name",
				blockType: "blockquote",
				section: "New name",
			},
		},
		{
			name: "nothing when the comment is not in the document",
			input: [heading("Setup"), para("Lead")],
			expected: undefined,
		},
	])("describes $name", ({ input, expected }, { expect }) => {
		const page = getSchema([
			...CommentExtensions,
			CommentMark,
			DiffTextRemovedMark,
			NodeComment.configure({ types: ["heading", "blockquote"] }),
		]).nodeFromJSON({ type: "doc", content: input })

		expect(getCommentAnchor(page, "c1")).toEqual(expected)
	})
})

describe("trimCommentContent", () => {
	it.for<{ name: string; input: JSONContent[]; expected: JSONContent[] }>([
		{
			name: "trims spaces around the text",
			input: [para("  looks good  ")],
			expected: [para("looks good")],
		},
		{
			name: "drops empty lines before and after the text",
			input: [para(), para(" "), para("looks good"), para(), para("  ")],
			expected: [para("looks good")],
		},
		{
			name: "keeps empty lines and spaces inside the text",
			input: [para("one  two"), para(), para("three")],
			expected: [para("one  two"), para(), para("three")],
		},
		{
			name: "trims inside a quote",
			input: [{ type: "blockquote", content: [para(" quoted ")] }],
			expected: [{ type: "blockquote", content: [para("quoted")] }],
		},
		{
			name: "keeps the indent of a code block's first line",
			input: [code("\n\n  indented\n\n")],
			expected: [code("  indented")],
		},
		{
			name: "keeps a divider at an edge",
			input: [para(" "), { type: "horizontalRule" }, para("after ")],
			expected: [{ type: "horizontalRule" }, para("after")],
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(trimCommentContent(commentDoc(input))).toEqual(
			commentDoc(expected).toJSON(),
		)
	})

	it("keeps a list item valid when its own line is empty", ({ expect }) => {
		const nested = {
			type: "bulletList",
			content: [{ type: "listItem", content: [para("x")] }],
		}
		const input = commentDoc([
			{
				type: "bulletList",
				content: [{ type: "listItem", content: [para(), nested] }],
			},
		])

		const trimmed = trimCommentContent(input)

		expect(() => {
			getSchema(CommentExtensions).nodeFromJSON(trimmed).check()
		}).not.toThrow()
		expect(JSON.stringify(trimmed)).toContain('"text":"x"')
	})

	it("returns null for a comment of only whitespace", ({ expect }) => {
		expect(
			trimCommentContent(commentDoc([para("  "), para(), code("\n ")])),
		).toBeNull()
	})
})

function commentDoc(content: JSONContent[]) {
	return getSchema(CommentExtensions).nodeFromJSON({
		type: "doc",
		content: content,
	})
}

function para(value?: string): JSONContent {
	return value
		? { type: "paragraph", content: [{ type: "text", text: value }] }
		: { type: "paragraph" }
}

function code(value: string): JSONContent {
	return { type: CODE_BLOCK_NAME, content: [{ type: "text", text: value }] }
}
