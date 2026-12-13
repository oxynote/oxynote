import { describe, it, vi } from "vitest"
import {
	SIDEBAR_ITEM_PLACEHOLDER_ID,
	documentTreeBreadcrumbs,
	documentTreeByLevel,
	documentTreePath,
	extractDocumentTreeElement,
	processDocumentTree,
	processTagTree,
	type SidebarItemAction,
} from "./sidebar"

// the tree builders take their menus from the caller, so the tests hand
// them a recognisable one instead of the app's real handlers. One object
// per id: a fresh closure per call would never compare equal to itself.
const _actions = new Map<string, SidebarItemAction>()

function action(id: string): SidebarItemAction {
	const existing = _actions.get(id)
	if (existing) {
		return existing
	}

	const made: SidebarItemAction = {
		id: id,
		name: id,
		icon: `lucide:${id}`,
		fn: () => undefined,
	}
	_actions.set(id, made)

	return made
}

const noActions = () => []
const noop = () => undefined
const MOVE_REFUSALS = {
	move: "Admins only",
	topLevel: "Admins only at the top",
	target: "Editors of the target only",
}

// isXid() only checks for a 20-character length, and
// createNameSlugWithId() rejects anything shorter
const ID_A = "a".padEnd(20, "0")
const ID_B = "b".padEnd(20, "0")
const ID_C = "c".padEnd(20, "0")
const BRANCH_A = "branch-a".padEnd(20, "0")

function treeElement(
	id: string,
	documentName: string,
	children?: DocumentTreeElement[] | null,
): DocumentTreeElement {
	return {
		id: id,
		documentName: documentName,
		icon: "lucide:file",
		protected: false,
		defaultBranchId: BRANCH_A,
		role: "admin",
		children: children,
	}
}

describe("processDocumentTree", () => {
	it("maps a flat tree onto sidebar items linking into the organization", ({
		expect,
	}) => {
		const items = processDocumentTree(
			[treeElement(ID_A, "Runbook", [])],
			null,
			"placeholder",
			"Acme Corp",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(items).toEqual([
			{
				id: ID_A,
				name: "Runbook",
				icon: "lucide:file",
				acceptsChildren: true,
				active: false,
				draggable: true,
				moveRefusal: expect.any(Function) as (
					parentId: string | null,
				) => string | null,
				url: `/Acme-Corp/Runbook-${ID_A}`,
				prefetchUrlOnInteraction: true,
				localOptimisticInsert: undefined,
				actions: [],
				children: [
					expect.objectContaining({ id: SIDEBAR_ITEM_PLACEHOLDER_ID }),
				],
			},
		])
	})

	it("marks the item whose id matches the active document", ({ expect }) => {
		const items = processDocumentTree(
			[treeElement(ID_A, "First", []), treeElement(ID_B, "Second", [])],
			ID_B,
			"placeholder",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(items.map((item) => item.active)).toEqual([false, true])
	})

	it("points an optimistically inserted item at '#' instead of its slug", ({
		expect,
	}) => {
		const [item] = processDocumentTree(
			[{ ...treeElement(ID_A, "Draft", []), localOptimisticInsert: true }],
			null,
			"placeholder",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(item?.url).toBe("#")
		expect(item?.localOptimisticInsert).toBe(true)
	})

	it("recurses into children", ({ expect }) => {
		const items = processDocumentTree(
			[treeElement(ID_A, "Parent", [treeElement(ID_B, "Child", [])])],
			null,
			"placeholder",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(items[0]?.children).toEqual([
			expect.objectContaining({ id: ID_B, name: "Child" }),
		])
	})

	it("gives an item with no children a single placeholder child", ({
		expect,
	}) => {
		const items = processDocumentTree(
			[treeElement(ID_A, "Leaf", null)],
			null,
			"Add a page",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(items[0]?.children).toEqual([
			{
				id: SIDEBAR_ITEM_PLACEHOLDER_ID,
				name: "Add a page",
				url: null,
				acceptsChildren: false,
				icon: null,
				active: false,
				draggable: false,
				actions: [],
				children: [],
			},
		])
	})

	it("gives an item with an empty child list a placeholder child too", ({
		expect,
	}) => {
		const items = processDocumentTree(
			[treeElement(ID_A, "Leaf", [])],
			null,
			"Add a page",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(items[0]?.children).toEqual([
			expect.objectContaining({ id: SIDEBAR_ITEM_PLACEHOLDER_ID }),
		])
	})

	it("returns a lone placeholder for an empty tree", ({ expect }) => {
		const items = processDocumentTree(
			[],
			null,
			"Add a page",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(items).toEqual([
			expect.objectContaining({
				id: SIDEBAR_ITEM_PLACEHOLDER_ID,
				name: "Add a page",
			}),
		])
	})

	it("shows a hidden document as a closed row that opens a document below it", async ({
		expect,
	}) => {
		const openRestricted = vi.fn()
		const actions = vi.fn(() => [action("delete-page")])
		const [item] = processDocumentTree(
			[
				{
					...treeElement(ID_A, "Secret", [treeElement(ID_B, "Open", [])]),
					role: "hidden",
				},
			],
			null,
			"placeholder",
			"Acme",
			actions,
			openRestricted,
			MOVE_REFUSALS,
		)

		await item?.onClick?.()

		expect.soft(item).toEqual({
			id: ID_A,
			name: "Secret",
			icon: "lucide:file",
			acceptsChildren: false,
			active: false,
			draggable: false,
			onClick: expect.any(Function) as () => void,
			actions: [],
			children: [expect.objectContaining({ id: ID_B, name: "Open" })],
		})
		expect.soft(openRestricted).toHaveBeenCalledExactlyOnceWith(ID_A)
		expect
			.soft(actions)
			.toHaveBeenCalledExactlyOnceWith(
				expect.objectContaining({ id: ID_B }),
				expect.objectContaining({ id: ID_A, role: "hidden" }),
			)
	})

	it.for([
		{
			name: "keeps a document a viewer cannot edit in place, with nothing to add",
			role: "viewer",
		},
		{
			name: "keeps a document the server has not confirmed in place, with nothing to add",
			role: undefined,
		},
	] as const)("$name", ({ role }, { expect }) => {
		const [item] = processDocumentTree(
			[{ ...treeElement(ID_A, "Read only", []), role: role }],
			null,
			"placeholder",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)

		expect(item).toEqual(
			expect.objectContaining({
				acceptsChildren: false,
				draggable: false,
				children: null,
			}),
		)
	})

	it("hands each document's actions the document and its parent", ({
		expect,
	}) => {
		const actions = vi.fn(() => [])
		const parent = treeElement(ID_A, "Parent", [treeElement(ID_B, "Child", [])])

		processDocumentTree(
			[parent],
			null,
			"placeholder",
			"Acme",
			actions,
			noop,
			MOVE_REFUSALS,
		)

		expect.soft(actions).toHaveBeenCalledTimes(2)
		expect
			.soft(actions)
			.toHaveBeenNthCalledWith(1, expect.objectContaining({ id: ID_B }), parent)
		expect.soft(actions).toHaveBeenNthCalledWith(2, parent, null)
	})

	it.for([
		{
			name: "lets an editor reorder a document under the same parent",
			role: "editor",
			target: ID_A,
			targetRole: "viewer",
			expected: null,
		},
		{
			name: "keeps an editor from moving a document to another parent",
			role: "editor",
			target: ID_C,
			targetRole: "editor",
			expected: "move",
		},
		{
			name: "keeps an editor from moving a document to the top level",
			role: "editor",
			target: null,
			targetRole: "editor",
			expected: "topLevel",
		},
		{
			name: "lets an admin move a document under a parent they edit",
			role: "admin",
			target: ID_C,
			targetRole: "editor",
			expected: null,
		},
		{
			name: "keeps an admin from moving a document under a parent they only view",
			role: "admin",
			target: ID_C,
			targetRole: "viewer",
			expected: "target",
		},
		{
			name: "lets an admin move a document to the top level",
			role: "admin",
			target: null,
			targetRole: "viewer",
			expected: null,
		},
	] as const)("$name", ({ role, target, targetRole, expected }, { expect }) => {
		const items = processDocumentTree(
			[
				{
					...treeElement(ID_A, "Parent", [
						{ ...treeElement(ID_B, "Moved", []), role: role },
					]),
					role: "viewer",
				},
				{ ...treeElement(ID_C, "Other", []), role: targetRole },
			],
			null,
			"placeholder",
			"Acme",
			noActions,
			noop,
			MOVE_REFUSALS,
		)
		const moved = items[0]?.children?.[0]

		expect(moved?.moveRefusal?.(target)).toBe(
			expected ? MOVE_REFUSALS[expected] : null,
		)
	})
})

function tagElement(
	id: string,
	tagName: string,
	documents?: DocumentTreeElement[] | null,
): TagTreeElement {
	return {
		id: id,
		tagName: tagName,
		color: "green",
		hidden: false,
		documents: documents,
	}
}

describe("processTagTree", () => {
	it("maps a tag onto a draggable row carrying its colour", ({ expect }) => {
		const items = processTagTree(
			[tagElement(ID_A, "Production")],
			null,
			"Acme",
			() => [action("hide-tag")],
			noActions,
			true,
			noop,
		)

		expect(items).toEqual([
			{
				id: ID_A,
				name: "Production",
				dotColor: "var(--selectable-color-6)",
				acceptsChildren: false,
				active: false,
				draggable: true,
				dragGroup: "tags",
				actions: [action("hide-tag")],
				children: null,
			},
		])
	})

	it("lists a tag's documents as links into the organization", ({ expect }) => {
		const items = processTagTree(
			[tagElement(ID_A, "Production", [treeElement(ID_B, "Runbook")])],
			null,
			"Acme Corp",
			noActions,
			(documentId, branchId, tagId) => [
				action(`remove-${documentId}@${branchId}-from-${tagId}`),
			],
			true,
			noop,
		)

		expect(items[0]?.children).toEqual([
			{
				id: ID_B,
				name: "Runbook",
				icon: "lucide:file",
				acceptsChildren: true,
				active: false,
				draggable: false,
				dragGroup: "tag-documents",
				url: `/Acme-Corp/Runbook-${ID_B}`,
				prefetchUrlOnInteraction: true,
				actions: [action(`remove-${ID_B}@${BRANCH_A}-from-${ID_A}`)],
				children: null,
			},
		])
	})

	it("offers no detach action to a row still waiting for its branch", ({
		expect,
	}) => {
		const optimistic = treeElement(ID_B, "Runbook")
		delete optimistic.defaultBranchId
		const items = processTagTree(
			[tagElement(ID_A, "Production", [optimistic])],
			null,
			"Acme",
			noActions,
			() => [action("remove-tag")],
			true,
			noop,
		)

		expect(items[0]?.children?.[0]?.actions).toEqual([])
	})

	it("recurses into a document's own children", ({ expect }) => {
		const items = processTagTree(
			[
				tagElement(ID_A, "Production", [
					treeElement(ID_B, "Parent", [treeElement(ID_C, "Child")]),
				]),
			],
			null,
			"Acme",
			noActions,
			noActions,
			true,
			noop,
		)

		expect(items[0]?.children?.[0]?.children).toEqual([
			expect.objectContaining({ id: ID_C, name: "Child", draggable: false }),
		])
	})

	it("marks the document that is currently open", ({ expect }) => {
		const items = processTagTree(
			[
				tagElement(ID_A, "Production", [
					treeElement(ID_B, "First"),
					treeElement(ID_C, "Second"),
				]),
			],
			ID_C,
			"Acme",
			noActions,
			noActions,
			true,
			noop,
		)

		expect(items[0]?.children?.map((child) => child.active)).toEqual([
			false,
			true,
		])
	})

	it("offers the detach action only to the documents carrying the tag", ({
		expect,
	}) => {
		const items = processTagTree(
			[
				tagElement(ID_A, "Production", [
					treeElement(ID_B, "Parent", [treeElement(ID_C, "Child")]),
				]),
			],
			null,
			"Acme",
			noActions,
			(documentId) => [action(`remove-${documentId}`)],
			true,
			noop,
		)
		const parent = items[0]?.children?.[0]

		expect(parent?.actions).toEqual([action(`remove-${ID_B}`)])
		expect(parent?.children?.[0]?.actions).toEqual([])
	})

	it("keeps a hidden tag out of the sidebar", ({ expect }) => {
		const items = processTagTree(
			[
				{ ...tagElement(ID_A, "Production"), hidden: true },
				tagElement(ID_B, "Staging"),
			],
			null,
			"Acme",
			noActions,
			noActions,
			true,
			noop,
		)

		expect(items.map((item) => item.name)).toEqual(["Staging"])
	})

	it("leaves a tag holding no documents without a child list", ({ expect }) => {
		const items = processTagTree(
			[tagElement(ID_A, "Empty", [])],
			null,
			"Acme",
			noActions,
			noActions,
			true,
			noop,
		)

		expect(items[0]?.children).toBeNull()
	})

	it("keeps a tag in place for a reader who does not manage tags", ({
		expect,
	}) => {
		const items = processTagTree(
			[tagElement(ID_A, "Production")],
			null,
			"Acme",
			noActions,
			noActions,
			false,
			noop,
		)

		expect(items[0]?.draggable).toBe(false)
	})

	it("shows a hidden document below a tagged one as a row that opens a document below it", async ({
		expect,
	}) => {
		const openRestricted = vi.fn()
		const items = processTagTree(
			[
				tagElement(ID_A, "Production", [
					treeElement(ID_B, "Tagged", [
						{
							...treeElement(ID_C, "Secret", [
								treeElement("d".padEnd(20, "0"), "Open"),
							]),
							role: "hidden",
						},
					]),
				]),
			],
			null,
			"Acme",
			noActions,
			noActions,
			true,
			openRestricted,
		)
		const hidden = items[0]?.children?.[0]?.children?.[0]

		await hidden?.onClick?.()

		expect.soft(hidden).toEqual(
			expect.objectContaining({
				name: "Secret",
				icon: "lucide:file",
				actions: [],
				children: [expect.objectContaining({ name: "Open" })],
			}),
		)
		expect.soft(hidden?.url).toBeUndefined()
		expect.soft(openRestricted).toHaveBeenCalledExactlyOnceWith(ID_C)
	})

	it("offers no detach action on a document the reader cannot edit", ({
		expect,
	}) => {
		const items = processTagTree(
			[
				tagElement(ID_A, "Production", [
					{ ...treeElement(ID_B, "Runbook"), role: "viewer" },
				]),
			],
			null,
			"Acme",
			noActions,
			() => [action("remove-tag")],
			true,
			noop,
		)

		expect(items[0]?.children?.[0]?.actions).toEqual([])
	})
})

describe("extractDocumentTreeElement", () => {
	it("returns the matching top-level element", ({ expect }) => {
		const target = treeElement(ID_B, "Second", [])

		expect(
			extractDocumentTreeElement(
				[treeElement(ID_A, "First", []), target],
				ID_B,
			),
		).toBe(target)
	})

	it("finds an element nested several levels deep", ({ expect }) => {
		const target = treeElement(ID_C, "Deep", [])
		const tree = [
			treeElement(ID_A, "Root", [treeElement(ID_B, "Middle", [target])]),
		]

		expect(extractDocumentTreeElement(tree, ID_C)).toBe(target)
	})

	it("returns null when no element matches", ({ expect }) => {
		expect(
			extractDocumentTreeElement([treeElement(ID_A, "First", [])], ID_C),
		).toBeNull()
	})

	it("returns null for an empty tree", ({ expect }) => {
		expect(extractDocumentTreeElement([], ID_A)).toBeNull()
	})
})

describe("documentTreeBreadcrumbs", () => {
	it("returns a single crumb when the target is at the root", ({ expect }) => {
		expect(
			documentTreeBreadcrumbs([treeElement(ID_A, "Runbook", [])], ID_A),
		).toEqual([
			{
				id: ID_A,
				name: "Runbook",
				icon: "lucide:file",
				href: `/Runbook-${ID_A}`,
			},
		])
	})

	it("returns the path from the root down to the target", ({ expect }) => {
		const tree = [
			treeElement(ID_A, "Root", [
				treeElement(ID_B, "Middle", [treeElement(ID_C, "Leaf", [])]),
			]),
		]

		expect(documentTreeBreadcrumbs(tree, ID_C).map((c) => c.name)).toEqual([
			"Root",
			"Middle",
			"Leaf",
		])
	})

	it("returns an empty array when the target is absent", ({ expect }) => {
		expect(
			documentTreeBreadcrumbs([treeElement(ID_A, "Root", [])], ID_C),
		).toEqual([])
	})

	it("returns an empty array for an empty tree", ({ expect }) => {
		expect(documentTreeBreadcrumbs([], ID_A)).toEqual([])
	})

	it("names a hidden document's crumb and points it at the closest document below", ({
		expect,
	}) => {
		const tree = [
			{
				...treeElement(ID_A, "Secret", [
					{
						...treeElement(ID_B, "Also secret", [
							treeElement(ID_C, "Leaf", []),
						]),
						role: "hidden" as const,
					},
				]),
				role: "hidden" as const,
			},
		]

		expect(documentTreeBreadcrumbs(tree, ID_C)).toEqual([
			{
				id: ID_A,
				name: "Secret",
				icon: "lucide:file",
				href: `/Leaf-${ID_C}`,
			},
			{
				id: ID_B,
				name: "Also secret",
				icon: "lucide:file",
				href: `/Leaf-${ID_C}`,
			},
			{
				id: ID_C,
				name: "Leaf",
				icon: "lucide:file",
				href: `/Leaf-${ID_C}`,
			},
		])
	})
})

describe("documentTreeByLevel", () => {
	it("lists the roots before any page below them", ({ expect }) => {
		const tree = [
			treeElement("a", "A", [treeElement("a1", "A1", [])]),
			treeElement("b", "B", null),
		]

		expect(documentTreeByLevel(tree).map((elem) => elem.id)).toEqual([
			"a",
			"b",
			"a1",
		])
	})

	it("takes one child from every parent before a second from any", ({
		expect,
	}) => {
		const tree = [
			treeElement("a", "A", [
				treeElement("a1", "A1", []),
				treeElement("a2", "A2", []),
				treeElement("a3", "A3", []),
			]),
			treeElement("b", "B", [treeElement("b1", "B1", [])]),
			treeElement("c", "C", [
				treeElement("c1", "C1", []),
				treeElement("c2", "C2", []),
			]),
		]

		expect(documentTreeByLevel(tree).map((elem) => elem.id)).toEqual([
			"a",
			"b",
			"c",
			"a1",
			"b1",
			"c1",
			"a2",
			"c2",
			"a3",
		])
	})

	it("finishes a level before it goes one deeper", ({ expect }) => {
		const tree = [
			treeElement("a", "A", [
				treeElement("a1", "A1", [treeElement("a1x", "A1X", [])]),
			]),
			treeElement("b", "B", [treeElement("b1", "B1", [])]),
		]

		expect(documentTreeByLevel(tree).map((elem) => elem.id)).toEqual([
			"a",
			"b",
			"a1",
			"b1",
			"a1x",
		])
	})

	it("returns an empty array for an empty tree", ({ expect }) => {
		expect(documentTreeByLevel([])).toEqual([])
	})
})

describe("documentTreePath", () => {
	it("returns the elements from the root down to the target", ({ expect }) => {
		const leaf = treeElement(ID_C, "Leaf", [])
		const middle = treeElement(ID_B, "Middle", [leaf])
		const root = treeElement(ID_A, "Root", [middle])

		expect(documentTreePath([root], ID_C)).toEqual([root, middle, leaf])
	})

	it("returns an empty array when the target is absent", ({ expect }) => {
		expect(documentTreePath([treeElement(ID_A, "Root", [])], ID_C)).toEqual([])
	})
})
