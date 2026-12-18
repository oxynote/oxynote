import type { AccessGroup, DocumentGrant } from "./api/access"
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

// hasDocumentAdmin tells whether the grants give someone the admin role.
// Core counts no role held through a team without members.
export function hasDocumentAdmin(
	grants: DocumentGrant[],
	groups: AccessGroup[],
): boolean {
	return grantsWithHolders(grants, groups).some(
		(grant) => grant.role === "admin",
	)
}

// hasDocumentMaintainer tells whether the grants make someone a maintainer,
// counting teams like hasDocumentAdmin does.
export function hasDocumentMaintainer(
	grants: DocumentGrant[],
	groups: AccessGroup[],
): boolean {
	return grantsWithHolders(grants, groups).some(
		(grant) =>
			grant.maintainer || (grant.options?.maintainerIds ?? []).length > 0,
	)
}

function grantsWithHolders(grants: DocumentGrant[], groups: AccessGroup[]) {
	return grants.filter(
		(grant) =>
			grant.subject.type === "user" ||
			groups.some(
				(group) => group.id === grant.subject.id && group.userIds.length > 0,
			),
	)
}

function documentRoleAllows(
	role: DocumentRole | undefined,
	least: DocumentRole,
): boolean {
	return !!role && DOCUMENT_ROLES.indexOf(role) >= DOCUMENT_ROLES.indexOf(least)
}
