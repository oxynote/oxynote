import { describe, it } from "vitest"
import { documentPermissions } from "./document-permissions"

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
