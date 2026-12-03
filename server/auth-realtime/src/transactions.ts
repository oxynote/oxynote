import * as Y from "yjs"

// y-tiptap stores a comment mark under its name plus a hash of its
// attributes, because comments may overlap.
const COMMENT_MARK = /^comment--[a-zA-Z0-9+/=]{8}$/

// a comment on a whole block lives in this block attribute.
const BLOCK_COMMENT = "nodeCommentId"

// the root types that are not the document's content.
const TITLE = "name"
const ICON = "icon"

// Part is a part of a document a change can touch.
type Part = "content" | "title" | "icon"

// Change says which parts of the document a transaction changed, leaving
// comments out.
export type Change = Record<Part, boolean>

// classifyChange reports which parts of the document the transaction
// changed. It reads the items the transaction inserted and deleted, so it
// runs in afterTransaction, before yjs collects deleted content.
export function classifyChange(tr: Y.Transaction): Change {
	const change: Change = { content: false, title: false, icon: false }
	const title = tr.doc.share.get(TITLE)
	const icon = tr.doc.share.get(ICON)

	const partOf = (item: Y.Item): Part => {
		if (title && Y.isParentOf(title, item)) {
			return "title"
		}

		if (icon && Y.isParentOf(icon, item)) {
			return "icon"
		}

		return "content"
	}

	// the texts whose characters or marks changed. Each is compared as a
	// whole, because y-tiptap rewrites a paragraph's marks when a comment
	// changes them, which can move another mark's boundaries without
	// changing what the text shows.
	const texts = new Map<Y.Text, Part>()

	const visit = (item: Y.Item) => {
		// a block's comment changes nothing, and neither does an item
		// that arrived already deleted: it was added and removed before
		// it reached this document.
		if (
			item.content instanceof Y.ContentDeleted ||
			item.parentSub === BLOCK_COMMENT
		) {
			return
		}

		const part = partOf(item)

		if (
			item.parent instanceof Y.Text &&
			item.parentSub === null &&
			(item.content instanceof Y.ContentString ||
				item.content instanceof Y.ContentFormat)
		) {
			texts.set(item.parent, part)
			return
		}

		change[part] = true
	}

	tr.afterState.forEach((after, client) => {
		const before = tr.beforeState.get(client) ?? 0
		const structs = tr.doc.store.clients.get(client) ?? []

		if (before === after) {
			return
		}

		// the client's structs from before on are the ones this
		// transaction added.
		for (
			let i = Y.findIndexSS(structs, before);
			i < structs.length;
			i++
		) {
			const struct = structs[i]

			if (struct instanceof Y.Item) {
				visit(struct)
			}
		}
	})

	Y.iterateDeletedStructs(tr, tr.deleteSet, (struct) => {
		if (struct instanceof Y.Item) {
			visit(struct)
		}
	})

	texts.forEach((part, text) => {
		const wasVisible = (item: Y.Item) =>
			item.id.clock <
				(tr.beforeState.get(item.id.client) ?? 0) &&
			(!item.deleted || Y.isDeleted(tr.deleteSet, item.id))

		if (
			render(text, wasVisible) !==
			render(text, (item) => !item.deleted)
		) {
			change[part] = true
		}
	})

	return change
}

// render writes out the text as the given items show it, each run with
// its marks and without comment marks, so two renders are equal when the
// text reads and looks the same.
function render(text: Y.Text, visible: (item: Y.Item) => boolean): string {
	const marks = new Map<string, unknown>()
	const runs: [string, string][] = []

	for (let item = text._start; item; item = item.right) {
		if (!visible(item)) {
			continue
		}

		if (item.content instanceof Y.ContentFormat) {
			// yjs types the value as an object, but a mark's end is null.
			const { key } = item.content
			const value: unknown = item.content.value

			if (COMMENT_MARK.test(key)) {
				continue
			}

			if (value === null) {
				marks.delete(key)
			} else {
				// an attribute set to null reads the same as one that is
				// absent. The editor gives every mark a null nodeCommentId,
				// while marks this service writes have none.
				marks.set(
					key,
					Object.entries(value as object)
						.filter(
							([, attribute]) =>
								attribute !==
								null,
						)
						.sort(([a], [b]) =>
							a.localeCompare(b),
						),
				)
			}

			continue
		}

		const shown = JSON.stringify(
			[...marks].sort(([a], [b]) => a.localeCompare(b)),
		)
		const content =
			item.content instanceof Y.ContentString
				? item.content.str
				: JSON.stringify(item.content.getContent())
		const last = runs.at(-1)

		if (last?.[0] === shown) {
			last[1] += content
		} else {
			runs.push([shown, content])
		}
	}

	return JSON.stringify(runs)
}
