import { DOCUMENT_ROLES, type DocumentRole } from "./api/document"

export interface DocumentPermissions {
	canEditContent: boolean
	canComment: boolean
	canManageHooks: boolean
	canTagBranch: boolean
	canRequestReview: boolean
	canManageBranches: boolean
	canAddChildDocument: boolean
	canDeleteDocument: boolean
	canReorderDocument: boolean
	canMoveDocumentToOtherParent: boolean
	canManageAccess: boolean
}

// documentPermissions lists what a role allows on a document, each with the
// least role core asks for the same action. Core sends a role with every
// row, so a row without one is not confirmed yet and allows nothing.
//
// Deleting needs more below the document, which only core knows, so it is
// offered to every editor.
export function documentPermissions(
	role: DocumentRole | undefined,
): DocumentPermissions {
	const editor = documentRoleAllows(role, "editor")
	const admin = documentRoleAllows(role, "admin")

	return {
		canEditContent: editor,
		canComment: editor,
		canManageHooks: editor,
		canTagBranch: editor,
		canRequestReview: editor,
		canManageBranches: editor,
		canAddChildDocument: editor,
		canDeleteDocument: editor,
		canReorderDocument: editor,
		canMoveDocumentToOtherParent: admin,
		canManageAccess: admin,
	}
}

function documentRoleAllows(
	role: DocumentRole | undefined,
	least: DocumentRole,
): boolean {
	return !!role && DOCUMENT_ROLES.indexOf(role) >= DOCUMENT_ROLES.indexOf(least)
}
