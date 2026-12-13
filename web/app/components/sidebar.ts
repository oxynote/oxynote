import type { Component } from "vue"

export type PlainActionFn = (() => void) | (() => Promise<void>)

// SidebarItemAction is one entry of a row's dropdown menu. A row with no
// actions renders no menu at all. An entry either runs fn when pressed or
// opens menu to the side, a component with controls of its own that emits
// close once it is done with the whole menu.
export type SidebarItemAction = {
	id: string
	name: string
	icon: string
} & (
	| { fn: PlainActionFn }
	| { menu: { component: Component; props: Record<string, unknown> } }
)

export const SIDEBAR_ITEM_PLACEHOLDER_ID = "placeholder"
const TAG_DRAG_GROUP = "tags"
const TAG_DOCUMENT_DRAG_GROUP = "tag-documents"

function sidebarItemPlaceholder(name: string): SidebarItem {
	return {
		id: SIDEBAR_ITEM_PLACEHOLDER_ID,
		name: name,
		url: null,
		acceptsChildren: false,
		icon: null,
		active: false,
		draggable: false,
		actions: [],
		children: [],
	}
}

export interface SidebarItem {
	id: string
	name: string
	url?: string | null
	onClick?: (() => void) | (() => Promise<void>) // URL takes precedence over onClick
	// an item dropped onto this one becomes its child; an item that takes
	// no children can still be reordered against its siblings by edge drop
	acceptsChildren: boolean
	icon?: string | null
	dotColor?: string // a coloured dot rendered in place of the icon
	count?: number | null
	countTooltip?: string
	active: boolean
	disabled?: boolean
	draggable: boolean
	// why the reader's role refuses to drop this item under the given
	// parent, or null when it allows it. Without it every drop in its drag
	// group is allowed
	moveRefusal?: (parentId: string | null) => string | null
	// items may only be dropped onto or next to items sharing this group,
	// which keeps each section's rows out of every other section
	dragGroup?: string
	actions: SidebarItemAction[]
	prefetchUrlOnInteraction?: boolean
	localOptimisticInsert?: boolean // used to indicate an item that is being optimistically inserted on the client
	shortcutTooltip?: {
		keyboardKey: { macOS: string; other: string }
		i18nKey: string | null
	}
	children: SidebarItem[] | null // null when the row has nothing to open
}

export interface SidebarItemCreate {
	parentId: string | null
}

export interface SidebarItemLocationUpdate {
	id: string
	parentId: string | null
	insertBeforeId: string | null
}

export interface DocumentMoveRefusals {
	move: string
	topLevel: string
	target: string
}

export interface DocumentBreadcrumb {
	id: string
	name: string
	href: string
	icon: string
}

export function processDocumentTree(
	data: DocumentTreeResponse,
	activeDocId: string | null,
	placeholderName: string,
	orgName: string,
	actions: (
		elem: DocumentTreeElement,
		parent: DocumentTreeElement | null,
	) => SidebarItemAction[],
	openRestricted: (documentId: string) => void,
	moveRefusals: DocumentMoveRefusals,
): SidebarItem[] {
	const roles = new Map<string, DocumentRole | undefined>()
	const collectRoles = (elems: DocumentTreeElement[]) => {
		for (const elem of elems) {
			roles.set(elem.id, elem.role)
			collectRoles(elem.children ?? [])
		}
	}

	collectRoles(data)

	// only an editor can drag a row, and a move within its parent needs no
	// more. A move to another parent needs an admin of the document and an
	// editor of the new parent.
	const moveRefusal = (
		elem: DocumentTreeElement,
		fromParentId: string | null,
		toParentId: string | null,
	) => {
		if (toParentId === fromParentId) {
			return null
		}

		if (!documentPermissions(elem.role).canMoveDocumentToOtherParent) {
			return toParentId === null ? moveRefusals.topLevel : moveRefusals.move
		}

		if (
			toParentId !== null &&
			!documentPermissions(roles.get(toParentId)).canAddChildDocument
		) {
			return moveRefusals.target
		}

		return null
	}

	const build = (
		elems: DocumentTreeElement[],
		parent: DocumentTreeElement | null,
	): SidebarItem[] => {
		return elems.map((v) => {
			const children = v.children?.length ? build(v.children, v) : null

			if (isDocumentRestricted(v)) {
				return {
					id: v.id,
					name: v.documentName,
					icon: v.icon,
					acceptsChildren: false,
					active: false,
					draggable: false,
					onClick: () => {
						openRestricted(v.id)
					},
					actions: [],
					children: children,
				}
			}

			const permissions = documentPermissions(v.role)

			return {
				id: v.id,
				name: v.documentName,
				icon: v.icon,
				acceptsChildren: permissions.canAddChildDocument,
				active: v.id === activeDocId,
				draggable: permissions.canReorderDocument,
				moveRefusal: (parentId) => moveRefusal(v, parent?.id ?? null, parentId),
				url: !v.localOptimisticInsert
					? `/${createNameSlug(orgName)}/${createNameSlugWithId(v.documentName, v.id)}`
					: "#",
				prefetchUrlOnInteraction: true,
				localOptimisticInsert: v.localOptimisticInsert,
				actions: actions(v, parent),
				children:
					children ??
					(permissions.canAddChildDocument
						? [sidebarItemPlaceholder(placeholderName)]
						: null),
			}
		})
	}

	const res = build(data, null)
	if (res.length === 0) {
		res.push(sidebarItemPlaceholder(placeholderName))
	}

	return res
}

export function processTagTree(
	data: TagTreeResponse,
	activeDocId: string | null,
	orgName: string,
	tagActions: (tag: TagTreeElement) => SidebarItemAction[],
	documentActions: (
		documentId: string,
		defaultBranchId: string,
		tagId: string,
	) => SidebarItemAction[],
	manageable: boolean,
	openRestricted: (documentId: string) => void,
): SidebarItem[] {
	return data
		.filter((v) => !v.hidden)
		.map((v) => ({
			id: v.id,
			name: v.tagName,
			dotColor: paletteColor(v.color),
			acceptsChildren: false,
			active: false,
			draggable: manageable,
			dragGroup: TAG_DRAG_GROUP,
			actions: tagActions(v),
			children: v.documents?.length
				? processTagDocuments(
						v.documents,
						activeDocId,
						orgName,
						v.id,
						documentActions,
						openRestricted,
					)
				: null,
		}))
}

// documents listed under a tag stay put: they are a view of the tag's
// membership, not the tree that decides where a document lives.
//
// Only the documents at the top of that list carry the tag, on their default
// branch. The ones below them are a document's own subtree, which the tag
// says nothing about, so the menu that detaches a document from the tag
// stops at the first level — and skips a row still waiting for the server
// to answer, which has no branch to detach yet.
function processTagDocuments(
	data: DocumentTreeElement[],
	activeDocId: string | null,
	orgName: string,
	tagId: string,
	documentActions: (
		documentId: string,
		defaultBranchId: string,
		tagId: string,
	) => SidebarItemAction[],
	openRestricted: (documentId: string) => void,
	carriesTag = true,
): SidebarItem[] {
	return data.map((v) => {
		const children = v.children?.length
			? processTagDocuments(
					v.children,
					activeDocId,
					orgName,
					tagId,
					documentActions,
					openRestricted,
					false,
				)
			: null

		// only the documents below a tagged one can be hidden, because core
		// leaves out a hidden tagged document
		if (isDocumentRestricted(v)) {
			return {
				id: v.id,
				name: v.documentName,
				icon: v.icon,
				acceptsChildren: false,
				active: false,
				draggable: false,
				dragGroup: TAG_DOCUMENT_DRAG_GROUP,
				onClick: () => {
					openRestricted(v.id)
				},
				actions: [],
				children: children,
			}
		}

		return {
			id: v.id,
			name: v.documentName,
			icon: v.icon,
			acceptsChildren: true,
			active: v.id === activeDocId,
			draggable: false,
			dragGroup: TAG_DOCUMENT_DRAG_GROUP,
			url: `/${createNameSlug(orgName)}/${createNameSlugWithId(v.documentName, v.id)}`,
			prefetchUrlOnInteraction: true,
			actions:
				carriesTag &&
				v.defaultBranchId &&
				documentPermissions(v.role).canTagBranch
					? documentActions(v.id, v.defaultBranchId, tagId)
					: [],
			children: children,
		}
	})
}

export function extractDocumentTreeElement(
	tree: DocumentTreeElement[],
	targetID: string,
): DocumentTreeElement | null {
	for (const elem of tree) {
		if (elem.id === targetID) {
			return elem
		}

		if (elem.children) {
			const found = extractDocumentTreeElement(elem.children, targetID)
			if (found) {
				return found
			}
		}
	}

	return null
}

// documentTreeBreadcrumbs returns an array of tree elements that
// represent a path to the target document. The last element (length-1)
// in the array is the target document.
export function documentTreeBreadcrumbs(
	tree: DocumentTreeElement[],
	targetId: string,
): DocumentBreadcrumb[] {
	const path = documentTreePath(tree, targetId)

	return path.map((elem, i) => {
		// a hidden document cannot be opened, so its crumb opens the closest
		// document below it on the path
		const opened = path.slice(i).find((e) => !isDocumentRestricted(e)) ?? elem
		const href = `/${createNameSlugWithId(opened.documentName, opened.id)}`

		return {
			id: elem.id,
			name: elem.documentName,
			icon: elem.icon,
			href: href,
		}
	})
}

// documentTreeByLevel lists the tree one level at a time, the roots first.
// Within a level every parent gives its first child before any parent
// gives its second, so no branch of the tree fills the front alone.
export function documentTreeByLevel(
	tree: DocumentTreeElement[],
): DocumentTreeElement[] {
	const res: DocumentTreeElement[] = []
	let level = tree

	while (level.length) {
		res.push(...level)

		const families = level.map((elem) => elem.children ?? [])
		const longest = Math.max(...families.map((family) => family.length))
		const next: DocumentTreeElement[] = []

		for (let i = 0; i < longest; i++) {
			next.push(...families.flatMap((family) => family[i] ?? []))
		}

		level = next
	}

	return res
}

// documentTreePath returns the elements from the top of the tree down to
// the target, the target last. It is empty when the target is not found.
export function documentTreePath(
	tree: DocumentTreeElement[],
	targetId: string,
): DocumentTreeElement[] {
	for (const elem of tree) {
		if (elem.id === targetId) {
			return [elem]
		}

		if (elem.children) {
			const subPath = documentTreePath(elem.children, targetId)
			if (subPath.length) {
				return [elem, ...subPath]
			}
		}
	}

	return []
}
