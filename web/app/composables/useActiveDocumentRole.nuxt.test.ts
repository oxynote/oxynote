import { beforeEach, describe, it } from "vitest"
import { clearQueryCache, runInApp, seedQueryData } from "./api/test-helpers"
import useActiveDocumentRole from "./useActiveDocumentRole"

const PARENT_ID = "parent".padEnd(20, "0")
const DOC_ID = "doc".padEnd(20, "0")

// the query cache and the editor store are app-wide singletons
describe("useActiveDocumentRole", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		useEditorStore().activeDocumentId = DOC_ID
	})

	it.for([
		{ parentRole: "viewer", role: "editor", expected: true },
		{ parentRole: "admin", role: "viewer", expected: false },
	] as const)(
		"answers $expected for every action of a $role below a $parentRole",
		({ parentRole, role, expected }, { expect }) => {
			seedTree(parentRole, role)
			const permissions = runInApp(() => useActiveDocumentRole())

			expect.soft(permissions.canEditContent.value).toBe(expected)
			expect.soft(permissions.canComment.value).toBe(expected)
			expect.soft(permissions.canManageHooks.value).toBe(expected)
			expect.soft(permissions.canTagBranch.value).toBe(expected)
			expect.soft(permissions.canRequestReview.value).toBe(expected)
			expect.soft(permissions.canManageBranches.value).toBe(expected)
			expect.soft(permissions.canDeleteDocument.value).toBe(expected)
			expect.soft(permissions.isTopLevelDocument.value).toBe(false)
		},
	)

	it("knows a document without a parent is at the top level", ({ expect }) => {
		seedQueryData(["documents", "tree"], [element(DOC_ID, "viewer")])
		const { isTopLevelDocument } = runInApp(() => useActiveDocumentRole())

		expect(isTopLevelDocument.value).toBe(true)
	})

	it.for([
		{ parentRole: "editor", expected: true },
		{ parentRole: "viewer", expected: false },
	] as const)(
		"answers $expected for duplicating an admin's document below a $parentRole",
		({ parentRole, expected }, { expect }) => {
			seedTree(parentRole, "admin")
			const { canDuplicateDocument } = runInApp(() => useActiveDocumentRole())

			expect(canDuplicateDocument.value).toBe(expected)
		},
	)

	it("lets a viewer duplicate a top-level document", ({ expect }) => {
		seedQueryData(["documents", "tree"], [element(DOC_ID, "viewer")])
		const { canDuplicateDocument } = runInApp(() => useActiveDocumentRole())

		expect(canDuplicateDocument.value).toBe(true)
	})

	it("allows nothing before the tree knows the document", ({ expect }) => {
		seedQueryData(["documents", "tree"], [])
		const { canComment, canDuplicateDocument } = runInApp(() =>
			useActiveDocumentRole(),
		)

		expect(canComment.value).toBe(false)
		expect(canDuplicateDocument.value).toBe(false)
	})

	it("allows nothing while no document is open", ({ expect }) => {
		useEditorStore().activeDocumentId = null
		seedTree("editor", "editor")
		const { canComment } = runInApp(() => useActiveDocumentRole())

		expect(canComment.value).toBe(false)
	})
})

function seedTree(parentRole: DocumentRole, role: DocumentRole) {
	seedQueryData(
		["documents", "tree"],
		[{ ...element(PARENT_ID, parentRole), children: [element(DOC_ID, role)] }],
	)
}

function element(id: string, role: DocumentRole): DocumentTreeElement {
	return {
		id: id,
		documentName: id,
		icon: "lucide:file",
		protected: false,
		role: role,
	}
}
