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

	it("lets an editor of the open page edit it", ({ expect }) => {
		seedTree("viewer", "editor")
		const { canEditPage, isTopLevelPage } = runInApp(() =>
			useActiveDocumentRole(),
		)

		expect.soft(canEditPage.value).toBe(true)
		expect.soft(isTopLevelPage.value).toBe(false)
	})

	it("keeps a viewer of the page from editing it", ({ expect }) => {
		seedTree("admin", "viewer")
		const { canEditPage } = runInApp(() => useActiveDocumentRole())

		expect(canEditPage.value).toBe(false)
	})

	it("knows a page without a parent is at the top level", ({ expect }) => {
		seedQueryData(["documents", "tree"], [element(DOC_ID, "viewer")])
		const { isTopLevelPage } = runInApp(() => useActiveDocumentRole())

		expect(isTopLevelPage.value).toBe(true)
	})

	it("allows nothing before the tree knows the page", ({ expect }) => {
		seedQueryData(["documents", "tree"], [])
		const { canEditPage } = runInApp(() => useActiveDocumentRole())

		expect(canEditPage.value).toBe(false)
	})

	it("allows nothing while no page is open", ({ expect }) => {
		useEditorStore().activeDocumentId = null
		seedTree("viewer", "viewer")
		const { canEditPage } = runInApp(() => useActiveDocumentRole())

		expect(canEditPage.value).toBe(false)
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
