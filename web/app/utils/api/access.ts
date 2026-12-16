// a workspace role can change the access to any document, so its change goes
// out once to the whole workspace instead of on each document's topic
export const WS_ACCESS_CHANGE_TOPIC = "change@access"

// the code core answers a 409 with when a group takes a name the
// workspace already uses.
export const ACCESS_GROUP_DUPLICATE_NAME_CODE = "access_group.duplicate_name"

// the codes core answers a 409 with when deleting a group, or changing its
// people, would leave a document without an admin or a maintainer.
export const ACCESS_GROUP_LAST_ADMIN_CODE = "access_group.last_admin"
export const ACCESS_GROUP_LAST_MAINTAINER_CODE = "access_group.last_maintainer"

// the codes core answers a 400 with when a document's new rules would leave it
// without an admin or a maintainer, or name a person or team it does not
// know.
export const DOCUMENT_ACCESS_NO_ADMIN_CODE = "document_access.no_admin"
export const DOCUMENT_ACCESS_NO_MAINTAINER_CODE =
	"document_access.no_maintainer"
export const DOCUMENT_ACCESS_UNKNOWN_SUBJECT_CODE =
	"document_access.unknown_subject"
export const DOCUMENT_ACCESS_UNKNOWN_MAINTAINER_CODE =
	"document_access.unknown_maintainer"

// the code core answers a 409 with when a document's rules change while it is
// saved or moved.
export const DOCUMENT_ACCESS_RULES_CHANGED_CODE =
	"document_access.rules_changed"

// the code core answers a 400 with when a reviewer cannot open the document.
export const DOCUMENT_ACCESS_REVIEWER_NO_ACCESS_CODE =
	"document_access.reviewer_no_access"

// a kind of workspace-wide item that owners can let members manage.
export type AccessResource = "tags" | "variables" | "data-sources"

export interface AccessSubject {
	type: "user" | "group"
	id: string
}

export interface ResourceManagers {
	resource: AccessResource
	managers: AccessSubject[]
	// whether the signed-in user may change this kind of item. Always true
	// for an owner.
	canEdit: boolean
}

export interface ResourceManagersUpdateRequest {
	// an empty list leaves the resource to the owners
	managers: AccessSubject[]
}

// a named set of workspace members that access can be given to. The UI
// calls it a team.
export interface AccessGroup {
	id: string
	organizationId: string
	name: string
	// the uploaded picture. Without one the team gets a generated picture.
	image: string | null
	// in the order the users joined the workspace
	userIds: string[]
	createdAt: string
	updatedAt: string
}

export interface AccessGroupRequest {
	name: string
}

export interface AccessGroupMembersRequest {
	// every user the group holds after the change
	userIds: string[]
}

// the roles a document can give everyone, and the roles a person or a team can
// be given on one. Only people and teams named on the document can be admins,
// and only everyone can be hidden from it.
export type DocumentEveryoneRole = Exclude<DocumentRole, "admin">
export type DocumentGrantRole = Exclude<DocumentRole, "hidden">

export interface DocumentGrant {
	subject: AccessSubject
	role: DocumentGrantRole
	// a maintainer is shown in the document header and is told about reviews and
	// hooks. Only an editor or an admin can be one. On a team it covers
	// everyone in the team, including people who join later.
	maintainer: boolean
	// only a team's grant has options. Core refuses them on a person's.
	options?: {
		// the people in the team who maintain the document while the whole team
		// does not
		maintainerIds: string[]
	}
}

export interface DocumentAccessRules {
	// the document whose rules apply. It is an ancestor while the document
	// inherits, and null when no document above has rules.
	sourceDocumentId: string | null
	inherited: boolean
	everyone: DocumentEveryoneRole
	grants: DocumentGrant[]
	// whether the signed-in user may change the rules
	canManage: boolean
}

export interface DocumentAccessRulesRequest {
	everyone: DocumentEveryoneRole
	grants: DocumentGrant[]
}
