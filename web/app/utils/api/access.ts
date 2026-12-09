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
