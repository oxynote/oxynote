import { describe, it } from "vitest"
import type {
	AccessGroup,
	DocumentGrant,
	DocumentGrantRole,
} from "./api/access"
import {
	documentPermissions,
	hasDocumentAdmin,
	hasDocumentMaintainer,
} from "./document-permissions"

describe("documentPermissions", () => {
	it.for([
		{ role: "admin", editor: true, admin: true },
		{ role: "editor", editor: true, admin: false },
		{ role: "viewer", editor: false, admin: false },
		{ role: "hidden", editor: false, admin: false },
		{ role: undefined, editor: false, admin: false },
	] as const)(
		"gives a $role editor actions $editor and admin actions $admin",
		({ role, editor, admin }, { expect }) => {
			expect(documentPermissions(role)).toEqual({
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
			})
		},
	)
})

describe("hasDocumentAdmin", () => {
	it.for([
		{
			name: "finds a person who is admin",
			input: () => [grant("user", "u1", "admin")],
			expected: true,
		},
		{
			name: "finds a team with people that is admin",
			input: () => [grant("group", "full", "admin")],
			expected: true,
		},
		{
			name: "skips a team without people",
			input: () => [grant("group", "empty", "admin")],
			expected: false,
		},
		{
			name: "skips a team the workspace no longer has",
			input: () => [grant("group", "gone", "admin")],
			expected: false,
		},
		{
			name: "finds no admin among editors",
			input: () => [grant("user", "u1", "editor")],
			expected: false,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(hasDocumentAdmin(input(), groups())).toBe(expected)
	})
})

describe("hasDocumentMaintainer", () => {
	it.for([
		{
			name: "finds a person who maintains",
			input: () => [{ ...grant("user", "u1", "editor"), maintainer: true }],
			expected: true,
		},
		{
			name: "finds a team with people that lists a maintainer",
			input: () => [
				{
					...grant("group", "full", "editor"),
					options: { maintainerIds: ["u1"] },
				},
			],
			expected: true,
		},
		{
			name: "skips a team without people that maintains",
			input: () => [{ ...grant("group", "empty", "editor"), maintainer: true }],
			expected: false,
		},
		{
			name: "finds no maintainer among unmarked grants",
			input: () => [grant("user", "u1", "admin")],
			expected: false,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(hasDocumentMaintainer(input(), groups())).toBe(expected)
	})
})

function grant(
	type: "user" | "group",
	id: string,
	role: DocumentGrantRole,
): DocumentGrant {
	return { subject: { type: type, id: id }, role: role, maintainer: false }
}

function groups(): AccessGroup[] {
	return [team("full", ["u1"]), team("empty", [])]
}

function team(id: string, userIds: string[]): AccessGroup {
	return {
		id: id,
		organizationId: "org-1",
		name: id,
		image: null,
		userIds: userIds,
		createdAt: "2026-01-01T00:00:00Z",
		updatedAt: "2026-01-01T00:00:00Z",
	}
}
