import type {
	AccessSubject,
	DocumentEveryoneRole,
	DocumentGrant,
} from "./access"
import type {
	DocumentComment,
	DocumentCommentAnchor,
	DocumentCommentReply,
} from "./comment"
import type {
	DocumentHookSettings,
	DocumentHookStatus,
	DocumentHookSummary,
	DocumentHookType,
} from "./document"

export type DocumentActivityTimelineCategory =
	| "document"
	| "content"
	| "branch"
	| "review"
	| "comment"
	| "hook"
	| "tag"
	| "access"

export type DocumentActivityTimelineActorKind =
	"user" | "assistant" | "mcp" | "system"

// a detached thread is also open or resolved
export type DocumentActivityTimelineCommentStatus =
	"open" | "resolved" | "detached"

export type DocumentActivityTimelineSort = "newest" | "oldest"

// an entry has to match every filter that is set. A filter with several
// values matches any of them.
export interface DocumentActivityTimelineParams {
	categories?: DocumentActivityTimelineCategory[]
	// leaves out the entries about the whole document
	branchIds?: string[]
	// also finds what agents did for these users, and the threads they
	// replied in
	userIds?: string[]
	actorKinds?: DocumentActivityTimelineActorKind[]
	// ISO timestamps. From is included and to is not.
	from?: string
	to?: string
	// leaves out everything but the comment.created entries
	commentStatuses?: DocumentActivityTimelineCommentStatus[]
	// keeps one thread, and adds its replies as entries
	commentId?: string
	sort?: DocumentActivityTimelineSort
	limit?: number
}

export interface DocumentActivityTimelineResponse {
	entries: DocumentActivityTimelineEntry[]
	// the cursor of the following page, null on the last one
	next: string | null
}

export interface DocumentActivityTimelineActor {
	kind: DocumentActivityTimelineActorKind
	// the user, or the user an agent acted for. Null for the system and
	// once the account is deleted.
	userId: string | null
}

// a document or a branch named by an entry
export interface DocumentActivityTimelineRef {
	id: string
	name: string
}

// the comment a thread starts with
export interface DocumentActivityTimelineCommentRef {
	id: string
	// null once the author's account is deleted
	authorId: string | null
	// null when it is not known what the comment was on
	anchor: DocumentCommentAnchor | null
}

export interface DocumentActivityTimelineReply extends Omit<
	DocumentCommentReply,
	"content"
> {
	// null once the reply is deleted
	content: DocumentCommentReply["content"] | null
	deletedAt: string | null
}

// the edit that deleted what a thread is on
export interface DocumentActivityTimelineLostEdit {
	// the content.edited entry, null when it is not known
	editId: string | null
	// everyone whose edits were saved with it
	editors: DocumentActivityTimelineActor[]
	at: string
}

// the thread as it is now, not as it was at the time of the entry
export interface DocumentActivityTimelineThread extends Omit<
	DocumentComment,
	"replies"
> {
	replies: DocumentActivityTimelineReply[]
	// null while the text or block is in the document
	detachedAt: string | null
	anchor: DocumentCommentAnchor | null
	// null while the text or block is in the document, and when it is not
	// known who deleted it
	lostEdit: DocumentActivityTimelineLostEdit | null
}

export interface DocumentActivityTimelineHook {
	id: string
	type: DocumentHookType
	// the settings at the time of the entry
	settings: DocumentHookSettings
}

export interface DocumentActivityTimelineTag {
	id: string
	name: string
	color: string
}

export interface DocumentActivityTimelineGrant extends Omit<
	DocumentGrant,
	"subject" | "options"
> {
	// name is set for a team and null for a person
	subject: AccessSubject & { name: string | null }
	// the people of a team who maintain the document while the whole team
	// does not
	maintainerIds: string[]
}

export interface DocumentActivityTimelineAccessChange {
	// null when the role of everyone did not change. A null side means the
	// document had, or now has, no rules of its own.
	everyone: {
		from: DocumentEveryoneRole | null
		to: DocumentEveryoneRole | null
	} | null
	added: DocumentActivityTimelineGrant[]
	removed: DocumentActivityTimelineGrant[]
	changed: {
		from: DocumentActivityTimelineGrant
		to: DocumentActivityTimelineGrant
	}[]
}

// what an entry's data holds for each type
export interface DocumentActivityTimelineData {
	"document.created": Record<string, never>
	// source is null when it is deleted or hidden from the reader
	"document.duplicated": { source: DocumentActivityTimelineRef | null }
	// either name can be empty
	"document.renamed": { from: string; to: string }
	"document.icon-changed": { from: string; to: string }
	// a null parent with topLevel false is deleted or hidden from the reader
	"document.moved": {
		topLevel: boolean
		parent: DocumentActivityTimelineRef | null
	}

	"content.edited": {
		// in blocks. The server does not count them yet, so it is always null.
		changes: { removed: number; added: number } | null
		// history entry ids, null when one of the versions is gone
		snapshots: { before: string; after: string } | null
	}

	// the entry's branch is the new one
	"branch.forked": { source: DocumentActivityTimelineRef }
	"branch.renamed": { from: string; to: string }
	"branch.protected": Record<string, never>
	"branch.unprotected": Record<string, never>
	// the entry's branch is the one that received the changes
	"branch.merged": {
		source: DocumentActivityTimelineRef
		approvedBy: string[]
		commentsCleared: number
		hooks: { added: number; updated: number; removed: number }
	}
	"branch.deleted": { name: string }

	// approvalReset is true when the reviewer had approved
	"review.requested": { reviewerId: string; approvalReset: boolean }
	"review.withdrawn": { reviewerId: string; approvalReset: boolean }
	"review.approved": Record<string, never>
	"review.unapproved": Record<string, never>

	"comment.created": {
		comment: DocumentActivityTimelineCommentRef
		thread: DocumentActivityTimelineThread
	}
	// sent only when the commentId param is set
	"comment.replied": {
		comment: DocumentActivityTimelineCommentRef
		replyId: string
	}
	"comment.resolved": { comment: DocumentActivityTimelineCommentRef }
	"comment.reopened": { comment: DocumentActivityTimelineCommentRef }
	// the actor is the system. The people who deleted the text are in editors.
	"comment.detached": {
		comment: DocumentActivityTimelineCommentRef
	} & Omit<DocumentActivityTimelineLostEdit, "at">

	"hook.created": { hook: DocumentActivityTimelineHook }
	"hook.updated": {
		hook: DocumentActivityTimelineHook
		previousSettings: DocumentHookSettings
	}
	"hook.deleted": { hook: DocumentActivityTimelineHook }
	"hook.reset": { hook: DocumentActivityTimelineHook }
	// summary is set only for GitHub hooks
	"hook.triggered": {
		hook: DocumentActivityTimelineHook
		summary: DocumentHookSummary | null
	}
	"hook.needs-attention": {
		hook: DocumentActivityTimelineHook
		status: DocumentHookStatus
	}

	"tag.assigned": { tag: DocumentActivityTimelineTag }
	"tag.unassigned": { tag: DocumentActivityTimelineTag }

	"access.rules-changed": DocumentActivityTimelineAccessChange
	"access.rules-inherited": DocumentActivityTimelineAccessChange
}

export type DocumentActivityTimelineType = keyof DocumentActivityTimelineData

// a union with one member per type, so a check of type narrows data
export type DocumentActivityTimelineEntry = {
	[T in DocumentActivityTimelineType]: {
		id: string
		type: T
		actor: DocumentActivityTimelineActor
		// null when the entry is about the whole document
		branch: DocumentActivityTimelineRef | null
		data: DocumentActivityTimelineData[T]
		createdAt: string
		// later than createdAt once the entry took in more changes
		updatedAt: string
	}
}[DocumentActivityTimelineType]
