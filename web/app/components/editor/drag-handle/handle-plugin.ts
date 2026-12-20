import {
	type ComputePositionConfig,
	type VirtualElement,
	autoUpdate,
	computePosition,
} from "@floating-ui/dom"
import type { Editor } from "@tiptap/core"
import { isChangeOrigin } from "@tiptap/extension-collaboration"
import type { Node } from "@tiptap/pm/model"
import {
	type EditorState,
	type Transaction,
	Plugin,
	PluginKey,
	NodeSelection,
} from "@tiptap/pm/state"
import {
	absolutePositionToRelativePosition,
	relativePositionToAbsolutePosition,
	ySyncPluginKey,
	type ProsemirrorBinding,
} from "@tiptap/y-tiptap"
import * as Y from "yjs"
import { Fragment, Slice } from "@tiptap/pm/model"
import type { HocuspocusProvider } from "@hocuspocus/provider"
import { findDraggableNodeAtCoords } from "./node-detection.js"
import { bindTouchLongPress, MOVE_THRESHOLD } from "../long-press"
import { startTouchDrag, type TouchDrag } from "./touch-drag"
import type { DragHandleDragging } from "./drag"
import { enableGapZones, disableGapZones } from "./gap-decorations"
import {
	handlePositionByNodeType,
	LIST_ITEM_TYPES,
	LIST_NODE_TYPES,
	NODE_TO_WRAPPER_TYPE,
} from "./config.js"
import {
	setDraggingNodeInAwareness,
	isNodeBeingDraggedByOther,
} from "../collaboration"

// ySyncPluginKey is declared as PluginKey<any> upstream; this is the slice of
// its state that the drag handle reads
interface YSyncPluginState {
	doc: Y.Doc
	type: Y.XmlFragment
	binding: ProsemirrorBinding
}

const findRelativePos = (
	state: EditorState,
	absolutePos: number,
): Y.RelativePosition | null => {
	const ystate = ySyncPluginKey.getState(state) as YSyncPluginState | undefined
	if (!ystate) {
		return null
	}

	// the library maps position 0 to the document start. Anchor it to the
	// first block instead, so the handle follows that block.
	if (absolutePos === 0) {
		return Y.createRelativePositionFromTypeIndex(ystate.type, 0)
	}

	return absolutePositionToRelativePosition(
		absolutePos,
		ystate.type,
		ystate.binding.mapping,
	)
}

const findAbsolutePos = (
	state: EditorState,
	relativePos: Y.RelativePosition | null,
) => {
	const ystate = ySyncPluginKey.getState(state) as YSyncPluginState | undefined
	if (!ystate || !relativePos) {
		return -1
	}

	// a resolved position of 0 is the document start, which is where a
	// handle on the first node legitimately lands; only a null means the
	// relative position no longer maps anywhere
	return (
		relativePositionToAbsolutePosition(
			ystate.doc,
			ystate.type,
			relativePos,
			ystate.binding.mapping,
		) ?? -1
	)
}

function getCSSText(element: Element) {
	let value = ""
	const style = getComputedStyle(element)

	for (const property of style) {
		value += `${property}:${style.getPropertyValue(property)};`
	}

	return value
}

function cloneElement(node: HTMLElement) {
	const clonedNode = node.cloneNode(true) as HTMLElement
	const sourceElements = [
		node,
		...Array.from(node.getElementsByTagName("*")),
	] as HTMLElement[]
	const targetElements = [
		clonedNode,
		...Array.from(clonedNode.getElementsByTagName("*")),
	] as HTMLElement[]

	sourceElements.forEach((sourceElement, index) => {
		const targetEl = targetElements[index]

		// If the source is a canvas, copy its bitmap into a fresh canvas
		if (sourceElement instanceof HTMLCanvasElement) {
			try {
				const newCanvas = document.createElement("canvas")

				// copy intrinsic size
				newCanvas.width = sourceElement.width
				newCanvas.height = sourceElement.height

				// copy drawn pixels
				const ctx = newCanvas.getContext("2d")
				if (ctx) {
					ctx.drawImage(sourceElement, 0, 0)
				}

				// copy computed styles
				newCanvas.style.cssText = getCSSText(sourceElement)

				// Replace the cloned canvas node with the new canvas that contains pixels
				if (targetEl?.parentNode) {
					targetEl.parentNode.replaceChild(newCanvas, targetEl)
					// update the corresponding entry in targetElements so later code
					// that references this array sees the replacement
					targetElements[index] = newCanvas
				}
			} catch {
				// If anything fails, fall back to copying styles onto the cloned element
				if (targetEl) {
					targetEl.style.cssText = getCSSText(sourceElement)
				}
			}
		} else {
			if (targetEl) {
				targetEl.style.cssText = getCSSText(sourceElement)
			}
		}
	})

	// Now that styles are copied, remove any decorator widgets from the clone.
	clonedNode
		.querySelectorAll<HTMLElement>(`[${CLONE_IGNORE_ATTR}="true"]`)
		.forEach((el) => {
			el.remove()
		})

	return clonedNode
}

function removeNode(node: HTMLElement) {
	node.parentNode?.removeChild(node)
}

/**
 * Find the parent list type for a list item at the given position.
 * Returns the list type name (e.g., "bulletList", "orderedList", "taskList") or null.
 */
function findParentListType(
	doc: Node,
	nodePos: number,
	node: Node,
): string | null {
	// Only look for parent list type if this is a list item
	if (!LIST_ITEM_TYPES.has(node.type.name)) {
		return null
	}

	try {
		// Resolve position inside the node (nodePos + 1) to ensure we get
		// the full ancestor chain including the list item's parent list
		const $pos = doc.resolve(nodePos + 1)

		// Walk up the tree to find the parent list
		for (let d = $pos.depth; d > 0; d--) {
			const ancestor = $pos.node(d)
			if (LIST_NODE_TYPES.has(ancestor.type.name)) {
				return ancestor.type.name
			}
		}
	} catch {
		// Ignore errors
	}

	return null
}

/**
 * Find the source wrapper bounds if dragging a node that requires a wrapper.
 * Returns { start, end } positions of the wrapper, or null if not applicable.
 */
function findSourceWrapperBounds(
	doc: Node,
	nodePos: number,
	node: Node,
): { start: number; end: number } | null {
	const wrapperTypeName = NODE_TO_WRAPPER_TYPE.get(node.type.name)
	if (!wrapperTypeName) {
		return null
	}

	try {
		const $pos = doc.resolve(nodePos + 1)

		for (let d = $pos.depth; d > 0; d--) {
			const ancestor = $pos.node(d)
			if (ancestor.type.name === wrapperTypeName) {
				return {
					start: $pos.before(d),
					end: $pos.after(d),
				}
			}
		}
	} catch {
		// Ignore errors
	}

	return null
}

// handleDragData sets up the drag event for the block at nodePos, and
// renders a drag image when asked. It drags that block alone, even when a
// selection covers more blocks.
function handleDragData(
	event: DragEvent,
	editor: Editor,
	nodePos: number,
	withDragImage: boolean,
) {
	const { view } = editor

	if (!event.dataTransfer) {
		return
	}

	const { doc, tr } = view.state

	const node = doc.nodeAt(nodePos)
	if (!node) {
		return
	}

	const slice = new Slice(Fragment.from(node), 0, 0)

	tr.setSelection(NodeSelection.create(doc, nodePos))
	event.dataTransfer.clearData()

	if (withDragImage) {
		const wrapper = document.createElement("div")
		const element = view.nodeDOM(nodePos) as HTMLElement | null

		if (element) {
			wrapper.append(cloneElement(element))
		}

		wrapper.style.position = "absolute"
		wrapper.style.top = "-10000px"
		document.body.append(wrapper)
		event.dataTransfer.setDragImage(wrapper, 0, 0)

		document.addEventListener(
			"drop",
			() => {
				removeNode(wrapper)
			},
			{ once: true },
		)
	}

	// Find the parent list type if dragging a list item
	const parentListType = findParentListType(doc, nodePos, node)

	// Find the source wrapper bounds if dragging a wrapped node (e.g., grid item in block grid)
	const sourceWrapperBounds = findSourceWrapperBounds(doc, nodePos, node)

	// Store the slice, parent list type, and wrapper bounds in view.dragging
	// The parentListType will be used when wrapping list items at the drop location
	// The sourceWrapperBounds will be used to prevent dropping adjacent to the source wrapper
	const dragging: DragHandleDragging = {
		slice,
		move: true,
		parentListType,
		sourceWrapperBounds,
	}
	view.dragging = dragging
	view.dispatch(tr)
}

export interface DragHandlePluginProps {
	pluginKey?: PluginKey | string
	editor: Editor
	element: HTMLElement
	provider?: HocuspocusProvider | null | undefined
	onNodeChange?: (data: {
		editor: Editor
		node: Node | null
		pos: number
		depth: number
	}) => void
	// a locked handle moved along with its node
	onNodeMove?: () => void
	// a touch hold began on a node
	onNodeHold?: () => void
	// the hold ended in place, which opens the node's menu
	onNodeLongPress?: () => void
	// the hold ended without a menu: it became a drag or the touch was cancelled
	onNodeHoldEnd?: () => void
	onElementDragStart?: (e: DragEvent) => void
	onElementDragEnd?: (e: DragEvent) => void
	onDragCancel?: () => void
	computePositionConfig?:
		| (ComputePositionConfig & { yOffset?: number; xOffset?: number })
		| ((
				editor: Editor,
				pos: number,
		  ) => ComputePositionConfig & { yOffset?: number; xOffset?: number })
	getReferencedVirtualElement?: () => VirtualElement | null
	locked?: boolean
}

interface DragHandlePluginState {
	depth: number
	lastWasRemote: boolean
}

const dragHandlePluginDefaultKey = new PluginKey("dragHandle")

export const DragHandlePlugin = ({
	pluginKey = dragHandlePluginDefaultKey,
	element,
	editor,
	provider,
	getReferencedVirtualElement,
	onNodeChange,
	onNodeMove,
	onNodeHold,
	onNodeLongPress,
	onNodeHoldEnd,
	onElementDragStart,
	onElementDragEnd,
	onDragCancel,
	locked,
}: DragHandlePluginProps) => {
	const wrapper = document.createElement("div")
	let currentNode: Node | null = null
	let currentNodePos = -1
	let currentNodeRelPos: Y.RelativePosition | null = null // needed for yjs mapping
	let pendingPositionNotification = false
	let followedElem: HTMLElement | null = null
	let stopFollowing: (() => void) | null = null
	let animationFrameId: number | null = null
	let pendingMouseCoords: { x: number; y: number } | null = null
	// the editor sees no mouse events while a modal menu is up, so the
	// pointer is followed on the document to know where it is once the
	// menu has closed
	let lastMouseCoords: { x: number; y: number } | null = null
	// the touch hold on a node, from the moment it opens until the finger
	// lifts. A held finger gets one try at a drag.
	let hold: {
		x: number
		y: number
		placed: Promise<void>
		dragTried: boolean
	} | null = null
	let touchDrag: TouchDrag | null = null
	let draggingNodeUid: string | null = null // tracks the UID of the node currently being dragged

	// resolve the plugin key once for use throughout the plugin
	const resolvedPluginKey: PluginKey<DragHandlePluginState> =
		typeof pluginKey === "string" ? new PluginKey(pluginKey) : pluginKey

	// the opacity is what fades. Visibility only flips once the fade has
	// run, if the handle's class transitions it too
	function hideHandle() {
		element.style.visibility = "hidden"
		element.style.opacity = "0"
		element.style.pointerEvents = "none"
	}

	function showHandle() {
		element.style.visibility = ""
		element.style.opacity = ""
		element.style.pointerEvents = "auto"
	}

	// the handle is a single element, so moving it to another node would
	// jump. A copy stays behind on the old node and fades out, and the
	// handle starts from nothing so that showHandle fades it in
	function leaveFadingCopy() {
		if (element.style.visibility === "hidden") {
			return
		}

		const copy = element.cloneNode(true) as HTMLElement
		copy.inert = true
		copy.setAttribute("aria-hidden", "true")
		copy.style.pointerEvents = "none"
		// a quick move can catch the handle still fading in
		copy.style.opacity = getComputedStyle(element).opacity
		wrapper.appendChild(copy)

		// the handle drops to 0 at once, with its transition off, and
		// showHandle fades it back in from there
		const transition = element.style.transition
		element.style.transition = "none"
		element.style.opacity = "0"
		// the browser only fades from a style it has already applied.
		// Measuring makes it apply the styles set so far: the handle at 0
		// and the copy at its starting opacity
		element.getBoundingClientRect()
		element.style.transition = transition

		copy.style.opacity = "0"
		// the copy goes once its fade has run, or at once without one
		void Promise.allSettled(
			copy.getAnimations().map((animation) => animation.finished),
		).then(() => {
			copy.remove()
		})
	}

	function repositionDragHandle(dom: Element, currentNodePos: number) {
		const virtualElement = getReferencedVirtualElement?.() ?? {
			getBoundingClientRect: () => dom.getBoundingClientRect(),
		}
		const config = handlePositionByNodeType(editor, currentNodePos)

		return computePosition(virtualElement, element, config).then((val) => {
			Object.assign(element.style, {
				position: val.strategy,
				left: `${val.x + config.xOffset}px`,
				top: `${val.y + config.yOffset}px`,
			})
		})
	}

	// findTrackedPos returns where the tracked node sits after a remote
	// change, or -1 when it is gone. A split can put the node's content and
	// uid into a new yjs element, and after a deletion the relative position
	// lands on the next node. So the uid decides which node is the right one.
	function findTrackedPos(state: EditorState): number {
		const pos = findAbsolutePos(state, currentNodeRelPos)
		const uid = currentNode?.attrs.uid as string | null | undefined

		if (!uid || (pos !== -1 && state.doc.nodeAt(pos)?.attrs.uid === uid)) {
			return pos
		}

		let found = -1
		state.doc.descendants((node, nodePos) => {
			if (found === -1 && node.attrs.uid === uid) {
				found = nodePos
			}

			return found === -1
		})

		if (found !== -1) {
			currentNodeRelPos = findRelativePos(state, found)
		}

		return found
	}

	function unfollowNode() {
		stopFollowing?.()
		stopFollowing = null
		followedElem = null
	}

	// followNode keeps a locked handle next to its node while the page
	// moves around it. A block above can also grow without a document
	// change, for example when its image loads.
	function followNode(nodeElem: HTMLElement) {
		unfollowNode()

		followedElem = nodeElem
		stopFollowing = autoUpdate(nodeElem, element, () => {
			void repositionDragHandle(nodeElem, currentNodePos)
			onNodeMove?.()
		})
	}

	function onDragStart(e: DragEvent) {
		// a listener before this one refused the drag, as read mode does
		if (e.defaultPrevented || currentNodePos === -1) {
			return
		}

		// Get the dragged node to check if another user is dragging it
		const draggedNode = editor.state.doc.nodeAt(currentNodePos)
		if (!draggedNode) {
			return
		}

		// Check if another user is dragging the same node (by UID)
		const nodeUid = draggedNode.attrs.uid as string | null | undefined
		if (nodeUid && isNodeBeingDraggedByOther(provider, nodeUid)) {
			// Another user is dragging this node - prevent the drag
			e.preventDefault()

			// call the cancel callback to reset cursor and other UI state
			onDragCancel?.()

			return
		}

		onElementDragStart?.(e)
		// a drag that starts during a touch hold is the touch drag. It shows
		// its own preview, and a script DataTransfer shows no drag image.
		handleDragData(e, editor, currentNodePos, hold === null)

		// Broadcast that we're dragging this node
		if (nodeUid) {
			draggingNodeUid = nodeUid
			setDraggingNodeInAwareness(provider, nodeUid)
		}

		enableGapZones(editor, draggedNode, currentNodePos)

		// disable pointer events on the handle to avoid flickering during drag;
		// we need to do this after the drag event has started otherwise the
		// drag might not start
		setTimeout(() => {
			element.style.pointerEvents = "none"
		}, 0)
	}

	function clearDragAwareness() {
		if (draggingNodeUid) {
			setDraggingNodeInAwareness(provider, null)
			draggingNodeUid = null
		}
	}

	/**
	 * Cancel an in-progress drag due to a remote change moving/deleting the node.
	 * This clears the drag state and dispatches a synthetic dragend event.
	 */
	function cancelDragDueToRemoteChange() {
		// clear the drag state on the view
		if (editor.view.dragging) {
			editor.view.dragging = null
		}

		// clear awareness
		clearDragAwareness()

		// disable gap zones
		disableGapZones()

		// call the cancel callback to reset cursor and other UI state
		onDragCancel?.()

		// a touch drag sends its own dragend. The finger may still be down,
		// so without the hold its next events do nothing.
		if (touchDrag) {
			const cancelled = touchDrag
			touchDrag = null
			hold = null
			cancelled.cancel()

			return
		}

		// dispatch a synthetic dragend event to clean up any drag-related UI
		const dragEndEvent = new DragEvent("dragend", {
			bubbles: true,
			cancelable: true,
		})
		element.dispatchEvent(dragEndEvent)
	}

	function onDragEnd(e: DragEvent) {
		onElementDragEnd?.(e)
		disableGapZones()
		clearDragAwareness()
		// prosemirror clears the drag only for a drop it handled itself, and a
		// drag left behind refuses every later touch hold
		editor.view.dragging = null

		element.style.pointerEvents = "auto"

		// redetect which node is under the cursor after the drop completes.
		// A drag cut short by unmounting the editor finds no view by then.
		setTimeout(() => {
			if (editor.isDestroyed) {
				return
			}

			void retargetHandle(e.clientX, e.clientY)
		}, 10)
	}

	function forgetNode() {
		hideHandle()

		currentNode = null
		currentNodePos = -1

		onNodeChange?.({ editor, node: null, pos: -1, depth: 0 })
	}

	// retargetHandle moves the handle to the node under the given point,
	// or takes it away when none is there. It returns the move, which ends
	// once the handle is in place, or null when there was no node.
	function retargetHandle(x: number, y: number) {
		const result = findDraggableNodeAtCoords(editor, x, y)
		if (!result) {
			forgetNode()
			return null
		}

		if (result.pos !== currentNodePos) {
			leaveFadingCopy()
		}

		currentNode = result.node
		currentNodePos = result.pos
		currentNodeRelPos = findRelativePos(editor.view.state, currentNodePos)

		onNodeChange?.({
			editor,
			node: currentNode,
			pos: currentNodePos,
			depth: result.depth,
		})
		const placed = repositionDragHandle(result.dom, currentNodePos)
		showHandle()
		return placed
	}

	// the lock kept the handle on its node whatever the pointer did, so
	// unlocking catches up with where the pointer is now: still on the
	// handle, on some block, or off the editor altogether
	function retargetAfterUnlock() {
		if (!lastMouseCoords) {
			return
		}

		const { x, y } = lastMouseCoords
		const target = document.elementFromPoint(x, y)
		if (wrapper.contains(target)) {
			return
		}

		if (editor.view.dom.contains(target)) {
			void retargetHandle(x, y)
			return
		}

		forgetNode()
	}

	// the handle sits in the margin, outside the editor, so the editor's own
	// mouseleave keeps it when the pointer moves onto it. Leaving the handle
	// for anywhere but the editor has to take it away instead
	function onHandleMouseLeave(e: MouseEvent) {
		if (locked) {
			return
		}

		const target = e.relatedTarget as globalThis.Node | null
		if (
			target &&
			(editor.view.dom.contains(target) || wrapper.contains(target))
		) {
			return
		}

		forgetNode()
	}

	function trackMouse(e: MouseEvent) {
		lastMouseCoords = { x: e.clientX, y: e.clientY }
	}

	element.addEventListener("dragstart", onDragStart)
	element.addEventListener("dragend", onDragEnd)
	element.addEventListener("mouseleave", onHandleMouseLeave)

	wrapper.appendChild(element)
	hideHandle()

	return {
		unbind() {
			element.removeEventListener("dragstart", onDragStart)
			element.removeEventListener("dragend", onDragEnd)
			element.removeEventListener("mouseleave", onHandleMouseLeave)

			if (animationFrameId) {
				cancelAnimationFrame(animationFrameId)
				animationFrameId = null
				pendingMouseCoords = null
			}
		},
		plugin: new Plugin<DragHandlePluginState>({
			key: resolvedPluginKey,

			state: {
				init() {
					return { depth: 0, lastWasRemote: false }
				},
				apply(
					tr: Transaction,
					value: DragHandlePluginState,
					_oldState: EditorState,
					state: EditorState,
				) {
					const isLocked = tr.getMeta("lockDragHandle") as boolean | undefined
					const hideDragHandle = tr.getMeta("hideDragHandle") as
						boolean | undefined

					// track whether this transaction is a remote change for the view update
					const isRemote = tr.docChanged && isChangeOrigin(tr)

					if (isLocked !== undefined) {
						const wasLocked = locked
						locked = isLocked

						if (wasLocked && !isLocked) {
							retargetAfterUnlock()
						}
					}

					if (hideDragHandle) {
						hideHandle()

						locked = false
						currentNode = null
						currentNodePos = -1
						pendingPositionNotification = false

						onNodeChange?.({ editor, node: null, pos: -1, depth: 0 })

						return {
							...value,
							depth: 0,
							lastWasRemote: isRemote,
						}
					}

					if (tr.docChanged && currentNodePos !== -1) {
						if (isChangeOrigin(tr)) {
							// For remote Y.js changes, use relative positions to track the node.
							// Don't use ProseMirror's mapping as it may incorrectly report
							// the position as deleted during Y.js conflict resolution.
							const newPos = findTrackedPos(state)

							// if we're dragging and the node moved or is gone due to
							// a remote change, cancel the drag to prevent
							// duplication/node merging issues
							if (draggingNodeUid && newPos !== currentNodePos) {
								cancelDragDueToRemoteChange()
							}

							// if the node is nowhere in the document, it was truly deleted
							if (newPos === -1) {
								hideHandle()
								currentNode = null
								currentNodePos = -1
								pendingPositionNotification = false
								onNodeChange?.({ editor, node: null, pos: -1, depth: 0 })
								return {
									...value,
									depth: 0,
									lastWasRemote: isRemote,
								}
							}

							if (newPos !== currentNodePos) {
								currentNodePos = newPos
								// update currentNode to match the new position in the updated doc
								currentNode = state.doc.nodeAt(currentNodePos)
								pendingPositionNotification = true
							}
						} else {
							// For local changes, use ProseMirror's mapping
							const mapResult = tr.mapping.mapResult(currentNodePos)
							if (mapResult.deleted) {
								// node was deleted - hide handle
								hideHandle()

								currentNode = null
								currentNodePos = -1
								pendingPositionNotification = false
								onNodeChange?.({ editor, node: null, pos: -1, depth: 0 })
								return {
									...value,
									depth: 0,
									lastWasRemote: isRemote,
								}
							}

							const newPos = tr.mapping.map(currentNodePos)
							if (newPos !== currentNodePos) {
								currentNodePos = newPos
								currentNode = state.doc.nodeAt(currentNodePos)
								currentNodeRelPos = findRelativePos(state, currentNodePos)
								pendingPositionNotification = true
							}
						}
					}

					return { ...value, lastWasRemote: isRemote }
				},
			},
			view: (view) => {
				// each view ends the binding it made: prosemirror can create a
				// second view of this plugin before it destroys the first
				const stopLongPress = bindTouchLongPress(view.dom, {
					onHold(event) {
						if (locked || view.dragging || !onNodeLongPress) {
							return false
						}

						const placed = retargetHandle(event.clientX, event.clientY)
						if (!placed) {
							return false
						}

						lastMouseCoords = null
						hold = {
							x: event.clientX,
							y: event.clientY,
							placed,
							dragTried: false,
						}
						onNodeHold?.()
						return true
					},
					onHoldMove(event) {
						if (touchDrag) {
							touchDrag.move(event)
							return
						}

						// a script dragstart ignores draggable, which is what keeps
						// a mouse from dragging in an editor that cannot be edited
						if (
							!hold ||
							hold.dragTried ||
							!editor.isEditable ||
							Math.hypot(event.clientX - hold.x, event.clientY - hold.y) <
								MOVE_THRESHOLD
						) {
							return
						}

						// a refused drag, as in read mode, leaves the release to
						// open the menu
						hold.dragTried = true
						const block = view.nodeDOM(currentNodePos)
						if (!(block instanceof HTMLElement)) {
							return
						}

						touchDrag = startTouchDrag(
							element,
							block,
							() => cloneElement(block),
							hold,
							currentNode && LIST_ITEM_TYPES.has(currentNode.type.name)
								? {
										// the item's first paragraph starts two positions in
										textLeft: view.coordsAtPos(currentNodePos + 2).left,
										editorLeft: view.dom.getBoundingClientRect().left,
									}
								: null,
						)
						if (touchDrag) {
							onNodeHoldEnd?.()
							touchDrag.move(event)
						}
					},
					onHoldEnd(event) {
						const ended = hold
						hold = null

						if (touchDrag) {
							if (event.type === "pointerup") {
								touchDrag.drop(event)
							} else {
								touchDrag.cancel()
							}

							touchDrag = null
							return
						}

						if (event.type !== "pointerup") {
							onNodeHoldEnd?.()
							return
						}

						// the menu anchors to the handle, so it opens once the
						// handle has reached the held block. A collaborator can have
						// deleted that block by then.
						void ended?.placed.then(() => {
							if (currentNodePos !== -1) {
								onNodeLongPress?.()
							}
						})
					},
				})

				element.draggable = editor.isEditable
				element.style.pointerEvents = "auto"

				editor.view.dom.parentElement?.appendChild(wrapper)
				document.addEventListener("mousemove", trackMouse)

				wrapper.style.pointerEvents = "none"
				wrapper.style.position = "absolute"
				wrapper.style.top = "0"
				wrapper.style.left = "0"

				return {
					update(_, oldState) {
						element.draggable = editor.isEditable

						// notify after apply so editor.state holds the updated
						// document, and even while locked so an open block menu
						// keeps the block's new position
						const shifted = pendingPositionNotification
						if (shifted) {
							pendingPositionNotification = false

							onNodeChange?.({
								editor,
								node: currentNode,
								pos: currentNodePos,
								depth: view.state.doc.resolve(currentNodePos).depth + 1,
							})
						}

						if (locked) {
							element.draggable = false

							const nodeElem =
								currentNodePos === -1 ? null : view.nodeDOM(currentNodePos)
							if (!(nodeElem instanceof HTMLElement)) {
								unfollowNode()
							} else if (shifted || nodeElem !== followedElem) {
								followNode(nodeElem)
							}

							return // don't reposition to another node while menu is open/closing
						}

						unfollowNode()

						if (view.state.doc.eq(oldState.doc) || currentNodePos === -1) {
							return
						}

						// Skip repositioning for remote changes to prevent flickering.
						// During live collaboration, remote changes can cause rapid
						// document updates that temporarily make DOM lookups unstable.
						// The handle position is already tracked via Y.js relative
						// positions in apply(), and will be repositioned on next
						// mousemove or local change.
						const pluginState = resolvedPluginKey.getState(view.state)
						if (pluginState?.lastWasRemote) {
							return
						}

						// Just reposition the handle to the current node's DOM position.
						// Don't re-detect which node to show the handle for - that would
						// cause flickering during live collaboration when text changes shift
						// positions slightly. The node detection only happens on mousemove.
						const dom = view.nodeDOM(currentNodePos) as HTMLElement | null
						if (dom?.nodeType === 1) {
							void repositionDragHandle(dom, currentNodePos)
						}
					},
					destroy() {
						stopLongPress()
						unfollowNode()

						if (touchDrag) {
							touchDrag.cancel()
							touchDrag = null
						} else if (hold) {
							onNodeHoldEnd?.()
						}

						hold = null
						document.removeEventListener("mousemove", trackMouse)

						// clear awareness if we were mid-drag
						clearDragAwareness()

						if (animationFrameId) {
							cancelAnimationFrame(animationFrameId)
							animationFrameId = null
							pendingMouseCoords = null
						}

						removeNode(wrapper)
					},
				}
			},
			props: {
				handleDOMEvents: {
					keydown(view) {
						if (locked) {
							return false
						}

						if (view.hasFocus()) {
							hideHandle()
							currentNode = null
							currentNodePos = -1
							onNodeChange?.({ editor, node: null, pos: -1, depth: 0 })

							return false
						}

						return false
					},
					mouseleave(_view, e) {
						if (locked) {
							return false
						}

						if (e.target && !wrapper.contains(e.relatedTarget as HTMLElement)) {
							hideHandle()

							currentNode = null
							currentNodePos = -1

							onNodeChange?.({ editor, node: null, pos: -1, depth: 0 })
						}

						return false
					},
					mousemove(view, e) {
						if (locked) {
							return false
						}

						pendingMouseCoords = { x: e.clientX, y: e.clientY }

						if (animationFrameId) {
							return false
						}

						animationFrameId = requestAnimationFrame(() => {
							animationFrameId = null

							if (!pendingMouseCoords) {
								return
							}

							const { x, y } = pendingMouseCoords
							pendingMouseCoords = null

							// Use the new nested-aware finder
							const result = findDraggableNodeAtCoords(editor, x, y)
							if (!result) {
								return
							}

							const { node, pos: nodePos, depth, dom: domNode } = result

							// Compare by position only, not by node reference, to avoid
							// false positives when the same logical node gets a new object
							// reference after document updates
							if (nodePos !== currentNodePos) {
								leaveFadingCopy()

								currentNode = node
								currentNodePos = nodePos
								currentNodeRelPos = findRelativePos(view.state, currentNodePos)

								onNodeChange?.({
									editor,
									node: currentNode,
									pos: currentNodePos,
									depth: depth,
								})
								void repositionDragHandle(domNode, currentNodePos)
								showHandle()
							}
						})

						return false
					},
				},
			},
		}),
	}
}
