import { createAccessControl } from "better-auth/plugins/access"
import {
	defaultStatements,
	memberAc,
	ownerAc,
} from "better-auth/plugins/organization/access"

// a workspace member's role. The auth service owns the list, and core
// keeps the same two roles.
export const ROLES = ["owner", "member"] as const

export type Role = (typeof ROLES)[number]

export function isRole(value: unknown): value is Role {
	return ROLES.includes(value as Role)
}

export const ac = createAccessControl(defaultStatements)

// the auth client needs the roles to type a role argument.
export const roles = {
	owner: ac.newRole(ownerAc.statements),
	member: ac.newRole(memberAc.statements),
}
