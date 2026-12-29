export function makeWsDocumentCommentChangeTopic(docId: string): string {
	return `change@documents.${docId}.comments`
}

export interface DocumentComment {
	id: string
	organizationId: string
	documentId: string
	branchId: string
	anchorBlockId: string
	// null once the author's account is deleted
	userId: string | null
	resolved: boolean
	resolvedBy?: string | null
	resolvedAt?: Date | string | null
	// null once the comment is deleted
	content: Record<string, any> | null
	createdAt: Date | string
	updatedAt?: Date | string | null
	// a deleted comment stays at the top of its thread while a reply is
	// left, so the thread keeps its start
	deletedAt?: Date | string | null
	replies?: DocumentCommentReply[]

	// present only on comments anchored to deleted diff content
	diffDeletionContext?: DocumentCommentDiffDeletionContext | null
}

export interface DocumentCommentReply {
	id: string
	organizationId: string
	commentId: string
	// null once the author's account is deleted
	userId: string | null
	content: Record<string, any>
	createdAt: Date | string
	updatedAt?: Date | string | null
}

// text anchor within a specific node of deleted content. used to
// reconstruct the exact text range that was commented on when the
// deleted node is displayed in the diff view.
export interface DocumentDiffDeletedContentTextAnchor {
	// the uid attribute of the deleted node in the original (published)
	// document. used to locate the node in the diff editor's position
	// map when re-injecting comment marks.
	nodeUid: string
	// character offset from the start of the node where the commented
	// text begins (ProseMirror position relative to the node's start).
	fromOffset: number
	// character offset from the start of the node where the commented
	// text ends (exclusive, same coordinate system as fromOffset).
	toOffset: number
	// when true, the from boundary of the reinjected mark should
	// extend leftward through adjacent removed/added text until it
	// reaches a comment mark with the same comment ID. if no matching
	// mark is found the boundary stays at fromOffset.
	snapFrom?: boolean
	// when true, the to boundary of the reinjected mark should
	// extend rightward through adjacent removed/added text until it
	// reaches a comment mark with the same comment ID. if no matching
	// mark is found the boundary stays at toOffset.
	snapTo?: boolean
}

// groups all metadata needed to anchor a comment to deleted content.
// present only on comments that reference content removed in a draft.
export interface DocumentCommentDiffDeletionContext {
	// for text comments: ordered list of text anchors within deleted
	// nodes. each entry identifies one node and the text range within
	// it. a single user selection spanning multiple consecutive deleted
	// nodes produces multiple entries.
	//
	// for node comments: omitted — the anchorBlockId on the parent
	// DocumentComment already identifies the deleted node.
	textAnchors?: DocumentDiffDeletedContentTextAnchor[]
}

// markDocumentCommentDeleted returns the comment as the server keeps it
// once deleted, or null when no reply is left to keep its thread.
export function markDocumentCommentDeleted(
	comment: DocumentComment,
): DocumentComment | null {
	if (!comment.replies?.length) {
		return null
	}

	return {
		...comment,
		content: null,
		deletedAt: new Date().toISOString(),
	}
}

export type DocumentCommentResponse = DocumentComment

export type DocumentCommentsResponse = DocumentComment[]

export type DocumentCommentRepliesResponse = DocumentCommentReply[]

// what a comment is on. The server keeps it for the time the text or the
// block is gone.
export interface DocumentCommentAnchor {
	// the commented text, or the text of the commented block
	text: string
	// null for a comment on text
	blockType: string | null
	// the closest heading above
	section: string | null
}

export interface DocumentCommentCreateRequest {
	content: Record<string, any>
	anchorBlockID: string
	branchId: string

	// left out when an existing comment is edited
	anchor?: DocumentCommentAnchor

	// set when creating a comment on diff mode deleted content
	diffDeletionContext?: DocumentCommentDiffDeletionContext
}

export type DocumentCommentCreateResponse = DocumentComment

export interface DocumentCommentReplyCreateRequest {
	content: Record<string, any>
}

export type DocumentCommentReplyCreateResponse = DocumentCommentReply

export type DocumentCommentUpdateRequest = DocumentCommentCreateRequest

export interface DocumentCommentStatusUpdateRequest {
	resolved: boolean
}

export type DocumentCommentReplyUpdateRequest =
	DocumentCommentReplyCreateRequest
