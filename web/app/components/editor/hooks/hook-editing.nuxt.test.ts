import { beforeEach, describe, it } from "vitest"
import { clearQueryCache, runInApp } from "~/composables/api/test-helpers"
import { seedDocumentRole } from "../../test-helpers"
import { useHookEditing } from "./hook-editing"

const DOC_ID = "doc".padEnd(20, "0")

// the query cache, the editor store and the editable cookie are app-wide
describe("useHookEditing", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		const editorStore = useEditorStore()
		editorStore.activeDocumentId = DOC_ID
		editorStore.setActiveBranchProtected(false)
		editorStore.setActiveBranchReadOnly(false)
		editorStore.setReviewableDiffActive(false)
		useEditorMeta().setEditable(true)
	})

	it("lets an editor change hooks on a read-only connection", ({ expect }) => {
		seedDocumentRole(DOC_ID, "editor")
		useEditorStore().setActiveBranchReadOnly(true)
		const hooks = runInApp(() => useHookEditing())

		expect.soft(hooks.canManageHooks.value).toBe(true)
		expect.soft(hooks.canEditHooks.value).toBe(true)
		expect.soft(hooks.isHookReadOnlyOrDiff.value).toBe(false)
	})

	it("keeps a viewer from changing hooks on a writable connection", ({
		expect,
	}) => {
		seedDocumentRole(DOC_ID, "viewer")
		const hooks = runInApp(() => useHookEditing())

		expect.soft(hooks.canManageHooks.value).toBe(false)
		expect.soft(hooks.canEditHooks.value).toBe(false)
		expect.soft(hooks.isHookReadOnlyOrDiff.value).toBe(true)
	})

	it.for([
		{
			name: "keeps an editor's hooks read-only in read mode",
			arrange: () => {
				useEditorMeta().setEditable(false)
			},
		},
		{
			name: "keeps an editor's hooks read-only on a protected branch",
			arrange: () => {
				useEditorStore().setActiveBranchProtected(true)
			},
		},
	])("$name", ({ arrange }, { expect }) => {
		seedDocumentRole(DOC_ID, "editor")
		arrange()
		const hooks = runInApp(() => useHookEditing())

		expect.soft(hooks.canManageHooks.value).toBe(true)
		expect.soft(hooks.canEditHooks.value).toBe(false)
		expect.soft(hooks.isHookReadOnlyOrDiff.value).toBe(true)
	})

	it("keeps an editor's hooks read-only while the diff shows", ({ expect }) => {
		seedDocumentRole(DOC_ID, "editor")
		useEditorStore().setReviewableDiffActive(true)
		const hooks = runInApp(() => useHookEditing())

		expect.soft(hooks.canEditHooks.value).toBe(true)
		expect.soft(hooks.isHookReadOnlyOrDiff.value).toBe(true)
	})
})
