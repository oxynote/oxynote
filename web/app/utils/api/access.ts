// the code core answers a 409 with when a group takes a name the
// workspace already uses.
export const ACCESS_GROUP_DUPLICATE_NAME_CODE = "access_group.duplicate_name"

// the codes core answers a 409 with when a deleted group would leave a
// page without an admin or a maintainer.
export const ACCESS_GROUP_LAST_ADMIN_CODE = "access_group.last_admin"
export const ACCESS_GROUP_LAST_MAINTAINER_CODE = "access_group.last_maintainer"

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
	// TODO: core does not store a team picture yet, so this is never set.
	image?: string | null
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
