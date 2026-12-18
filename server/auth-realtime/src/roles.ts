import { createAccessControl } from "better-auth/plugins/access"
import {
	defaultStatements,
	memberAc,
	ownerAc,
} from "better-auth/plugins/organization/access"

// a workspace member's role. The web app and core keep the same two
// roles.
const ROLES = ["owner", "member"] as const

export type Role = (typeof ROLES)[number]

// the role that manages the workspace and sees everything in it.
// better-auth gives it to whoever creates the workspace and keeps at
// least one member holding it.
export const OWNER_ROLE = "owner" satisfies Role

export const ac = createAccessControl(defaultStatements)

// what a member may do with a document comes from core's access rules.
// Inside better-auth a member may not manage the workspace, its members or
// its invitations.
export const roles = {
	owner: ac.newRole(ownerAc.statements),
	member: ac.newRole(memberAc.statements),
}

export function isRole(value: unknown): value is Role {
	return ROLES.includes(value as Role)
}
