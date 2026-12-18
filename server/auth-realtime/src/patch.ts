// changes a live Y.XmlElement into a new version of its block, touching
// only what differs. The Yjs items of the rest stay, so a person's typing
// into them still lands.
import { isDeepStrictEqual } from "node:util"
import type * as Y from "yjs"
import { updateYFragment } from "y-prosemirror"
import { childBlocks, uidOf } from "./merge.js"
import type { PMNode } from "./operations.js"
import { schema, setAttr, toXmlElement } from "./ydocument.js"

// patchElement changes element from live, what it holds now, to next.
// Child blocks match by uid.
export function patchElement(
	element: Y.XmlElement,
	live: PMNode,
	next: PMNode,
): void {
	if (isDeepStrictEqual(live, next)) {
		return
	}

	const nextChildren = childBlocks(next)
	const liveChildren = childBlocks(live)

	// a textblock goes through y-prosemirror, which diffs by position.
	// Child blocks match by uid below instead, because a diff by position
	// would turn one into another.
	if (!nextChildren || !liveChildren) {
		// NOCOV: a live block always belongs to a document.
		if (!element.doc) {
			throw new Error(
				`${element.nodeName} is not in a document`,
			)
		}

		updateYFragment(
			element.doc,
			element,
			schema.nodeFromJSON(next),
			{
				mapping: new Map(),
				isOMark: new Map(),
			},
		)

		return
	}

	patchAttrs(element, live.attrs ?? {}, next.attrs ?? {})

	const liveByUid = new Map(
		liveChildren.map((child) => [uidOf(child), child]),
	)
	const nextUids = new Set(nextChildren.map(uidOf))
	const removed = liveChildren.flatMap((child, index) =>
		nextUids.has(uidOf(child)) ? [] : [index],
	)

	// delete from the back, so the indexes still to come stay right.
	for (const index of removed.reverse()) {
		element.delete(index, 1)
	}

	// elementUids follows the uids of element's children while they
	// change.
	const elementUids = liveChildren
		.map(uidOf)
		.filter((uid) => nextUids.has(uid))

	nextChildren.forEach((child, index) => {
		const uid = uidOf(child)
		const currentIndex = elementUids.indexOf(uid)
		const liveChild = liveByUid.get(uid)

		if (currentIndex === index && liveChild?.type === child.type) {
			patchElement(
				element.get(index) as Y.XmlElement,
				liveChild,
				child,
			)

			return
		}

		// a child that moved or changed type is written again where it
		// now sits.
		if (currentIndex >= index) {
			element.delete(currentIndex, 1)
			elementUids.splice(currentIndex, 1)
		}

		element.insert(index, [toXmlElement(child)])
		elementUids.splice(index, 0, uid)
	})
}

// patchAttrs writes the attributes of next that differ from live, and
// removes the ones next leaves out.
function patchAttrs(
	element: Y.XmlElement,
	live: Record<string, unknown>,
	next: Record<string, unknown>,
): void {
	for (const key of new Set([
		...Object.keys(live),
		...Object.keys(next),
	])) {
		if (!isDeepStrictEqual(live[key], next[key])) {
			setAttr(element, key, next[key])
		}
	}
}
