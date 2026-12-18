import { isDeepStrictEqual } from "node:util"
import type { PMNode } from "./operations.js"

const TABLE_CHANGED =
	"the table's rows or columns changed while you wrote it; call get_document for the branch, then send the write again"
const BLOCK_MOVED =
	"someone else moved a block you moved while you wrote; call get_document for the branch, then send the write again"

// mergeBlock merges ours, the writer's version of a block, into live.
// base is the block as the writer last read or wrote it. Nodes match by
// uid. A node ours left as in base takes its live version. Where both
// sides changed a node, ours wins. A child either side deleted stays
// deleted. base and ours must come from one serializer, because an
// unchanged node is found by deep equality.
export function mergeBlock(base: PMNode, live: PMNode, ours: PMNode): PMNode {
	const baseByUid = nodesByUid(base)
	const liveByUid = nodesByUid(live)

	const mergeNode = (node: PMNode): PMNode => {
		const uid = uidOf(node)
		const baseNode = baseByUid.get(uid)
		const liveNode = liveByUid.get(uid)

		if (!baseNode || !liveNode) {
			return node
		}

		if (isDeepStrictEqual(baseNode, node)) {
			return liveNode
		}

		// the sides hold the node as different types, so both changed it
		// and ours wins whole.
		if (liveNode.type !== node.type) {
			return node
		}

		const children = childBlocks(node)

		// the writer changed this node and it holds no child blocks, so
		// its version wins whole.
		if (!children) {
			return node
		}

		// the node's own attributes come from the side that changed them.
		const source = isDeepStrictEqual(
			{ ...baseNode, content: [] },
			{ ...node, content: [] },
		)
			? liveNode
			: node

		const baseChildren = childBlocks(baseNode) ?? []
		const content = mergeChildren(
			baseChildren,
			childBlocks(liveNode) ?? [],
			children,
		).map(mergeNode)

		if (node.type === "table") {
			checkTable(
				[baseNode, ...baseChildren],
				liveByUid,
				content,
			)
		}

		return { ...source, content }
	}

	const merged = mergeNode(ours)

	// a block both sides moved to different places is kept in both, and
	// the editor would then hold two copies of it.
	if (holdsUidTwice(merged)) {
		throw new Error(BLOCK_MOVED)
	}

	return merged
}

// childBlocks returns a node's children when they are blocks, each with a
// uid, or undefined for a node of text.
export function childBlocks(node: PMNode): PMNode[] | undefined {
	const content = node.content ?? []

	return content.length > 0 && content.every((child) => uidOf(child))
		? content
		: undefined
}

// uidOf returns the uid of node, or an empty string when it has none.
export function uidOf(node: PMNode): string {
	const uid = node.attrs?.uid

	return typeof uid === "string" ? uid : ""
}

// checkTable refuses a table the writer changed when the person moved
// its rows or columns, or when the merged rows differ in width. The merge
// would undo the move or put cells under the wrong header. base holds
// the table and its rows as the writer read them.
function checkTable(
	base: PMNode[],
	liveByUid: Map<string, PMNode>,
	rows: PMNode[],
): void {
	const widths = new Set(rows.map((row) => childUids(row).length))
	const moved = base.some((node) => {
		const uids = childUids(node)
		const liveUids = childUids(liveByUid.get(uidOf(node)))

		return !isDeepStrictEqual(
			uids.filter((uid) => liveUids.includes(uid)),
			liveUids.filter((uid) => uids.includes(uid)),
		)
	})

	if (widths.size > 1 || moved) {
		throw new Error(TABLE_CHANGED)
	}
}

// childUids returns the uids of node's children, or none for a missing
// node.
function childUids(node: PMNode | undefined): string[] {
	return (node?.content ?? []).map(uidOf)
}

// holdsUidTwice reports whether two blocks in block share a uid.
function holdsUidTwice(block: PMNode): boolean {
	const seen = new Set<string>()

	const twice = (node: PMNode): boolean => {
		const uid = uidOf(node)

		if (seen.has(uid)) {
			return true
		}

		seen.add(uid)

		return (childBlocks(node) ?? []).some(twice)
	}

	return twice(block)
}

// mergeChildren lists the children of a merged node: the writer's, less
// the ones the person deleted, with the ones the person added after the
// live child they follow.
function mergeChildren(
	base: PMNode[],
	live: PMNode[],
	ours: PMNode[],
): PMNode[] {
	const baseUids = new Set(base.map(uidOf))
	const liveUids = new Set(live.map(uidOf))
	const merged = ours.filter(
		(child) =>
			!baseUids.has(uidOf(child)) ||
			liveUids.has(uidOf(child)),
	)
	let insertAt = 0

	for (const child of live) {
		const index = merged.findIndex(
			(kept) => uidOf(kept) === uidOf(child),
		)

		if (index >= 0) {
			insertAt = index + 1
		} else if (!baseUids.has(uidOf(child))) {
			merged.splice(insertAt, 0, child)
			insertAt++
		}
	}

	return merged
}

// nodesByUid maps the uid of block, and of every block inside it, to
// that block.
function nodesByUid(block: PMNode): Map<string, PMNode> {
	const nodes = new Map<string, PMNode>()

	const add = (node: PMNode): void => {
		nodes.set(uidOf(node), node)
		childBlocks(node)?.forEach(add)
	}

	add(block)

	return nodes
}
