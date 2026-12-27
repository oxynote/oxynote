import { cn } from "#layers/ui/app/lib/utils"
import Document from "@tiptap/extension-document"
import type { Editor, JSONContent } from "@tiptap/core"
import type { Node as PMNode } from "@tiptap/pm/model"
import { Transform } from "@tiptap/pm/transform"
import {
	TaskItem,
	TaskList,
	BulletList,
	OrderedList,
	ListItem,
	ListKeymap,
} from "@tiptap/extension-list"
import Heading from "@tiptap/extension-heading"
import Blockquote from "@tiptap/extension-blockquote"
import Paragraph from "@tiptap/extension-paragraph"
import Text from "@tiptap/extension-text"
import HorizontalRule from "@tiptap/extension-horizontal-rule"
import Underline from "@tiptap/extension-underline"
import Bold from "@tiptap/extension-bold"
import Code from "@tiptap/extension-code"
import Italic from "@tiptap/extension-italic"
import Strike from "@tiptap/extension-strike"
import { CodeBlock } from "../blocks/code-block"
import { deletePendingCommentMarks } from "./comment-mark"
import { deletePendingNodeComments } from "./node-comment-extension"
import { COMMENT_MARK_NAME } from "../mark-names"
import { LinkMark } from "../link/link-mark"
import { DIFF_COMMENT_TX_META } from "../diff/diff-content-lock"

const PENDING_COMMENT_ID = "pending"

let pendingCounter = 0

export function createPendingCommentId(userId: string): string {
	return `${PENDING_COMMENT_ID}-${userId}-${++pendingCounter}`
}

export function isPendingCommentId(commentId: string): boolean {
	return commentId.startsWith(`${PENDING_COMMENT_ID}-`)
}

export function pendingCommentBelongsToActiveUser(
	commentId: string,
	activeUserId: string,
): boolean {
	return commentId.startsWith(`${PENDING_COMMENT_ID}-${activeUserId}-`)
}

export const CommentExtensions = [
	Document,
	Text,
	Paragraph,
	Heading.configure({ levels: [1, 2, 3] }).extend({
		marks: "",
	}),
	Bold,
	Code,
	Italic,
	LinkMark,
	Strike,
	Underline,
	HorizontalRule,
	Blockquote,
	ListItem,
	ListKeymap,
	BulletList,
	OrderedList,
	TaskList,
	TaskItem.configure({ nested: true }),
	CodeBlock.extend({
		marks: "",
	}).configure({
		type: "comment",
	}),
]

export const CommentClass = cn(
	"prose prose-neutral dark:prose-invert focus:outline-none w-full max-w-none text-2base bg-transparent",
	"prose-blockquote:[quotes:none] prose-blockquote:not-italic prose-blockquote:font-normal prose-blockquote:m-0",
	"prose-h1:text-[1.5em] prose-h2:text-[1.3em] prose-h3:text-[1.1em]",
	// the prose utility spaces blocks for documents, and its selectors are
	// more specific than these, so the tighter comment spacing needs !
	"[&>*]:my-2! [&_p]:my-1! [&_li]:my-0!",
	"[&>:first-child]:mt-0! [&>:last-child]:mb-0!",
)

export function deletePendingCommentData(
	editor: Editor,
	activeUserId: string,
	onDelete?: (id: string) => void,
	isDiffEditor?: boolean,
	excludeId?: string | null,
) {
	if (!activeUserId) {
		return
	}

	deletePendingCommentMarks(
		editor,
		activeUserId,
		onDelete,
		isDiffEditor,
		excludeId,
	)
	deletePendingNodeComments(
		editor,
		activeUserId,
		onDelete,
		isDiffEditor,
		excludeId,
	)
}

// deletes the comment mark or node attribute for a specific comment
// from the given editor after a comment is resolved or deleted.
export function deleteCommentFromEditor(
	editor: Editor,
	commentId: string,
	isTextComment: boolean,
	isDiffEditor?: boolean,
) {
	const { state, view } = editor
	const { tr } = state

	if (isTextComment) {
		const markType = state.schema.marks[COMMENT_MARK_NAME]
		if (!markType) return

		state.doc.descendants((node, pos) => {
			if (!node.isText) return

			const mark = node.marks.find(
				(m) => m.type === markType && m.attrs.commentId === commentId,
			)

			if (mark) {
				tr.removeMark(pos, pos + node.nodeSize, mark)
			}
		})
	} else {
		state.doc.descendants((node, pos) => {
			if (node.attrs.nodeCommentId === commentId) {
				tr.setNodeMarkup(pos, undefined, {
					...node.attrs,
					nodeCommentId: null,
				})
			}
		})
	}

	if (tr.steps.length > 0) {
		if (isDiffEditor) {
			tr.setMeta(DIFF_COMMENT_TX_META, true)
		}

		view.dispatch(tr)
	}
}

// trimCommentContent cuts whitespace and empty blocks off both ends of a
// comment, and returns null when nothing is left. A code block keeps the
// indent of its first line.
export function trimCommentContent(doc: PMNode): JSONContent | null {
	let from = -1
	let to = -1

	doc.descendants((node, pos, parent) => {
		if (node.isText) {
			const text = node.text ?? ""
			const start = text.search(/\S/)
			if (start === -1) {
				return
			}

			if (from === -1) {
				from = parent?.type.spec.code
					? pos + text.lastIndexOf("\n", start) + 1
					: pos + start
			}

			to = pos + text.trimEnd().length
		} else if (node.isLeaf) {
			if (from === -1) {
				from = pos
			}

			to = pos + node.nodeSize
		}
	})

	if (from === -1) {
		return null
	}

	// a plain cut can drop a node the schema requires, such as the first
	// paragraph of a list item. Deleting the ends keeps the document valid.
	return new Transform(doc)
		.delete(to, doc.content.size)
		.delete(0, from)
		.doc.toJSON() as JSONContent
}
