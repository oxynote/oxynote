import type { Position } from "@vueuse/core"
import type { CSSProperties } from "vue"
import type { SidebarItem } from "~/components/sidebar"
import { cn } from "#layers/ui/app/lib/utils"

export interface SidebarDraggableOptions {
	disabled?: MaybeRefOrGetter<boolean>
	minDistance?: number // minimum distance required to trigger a drag
	// a drop here would leave this item where it already is, so it is no
	// target for it
	noopFor?: MaybeRefOrGetter<string | null | undefined>
	// called with the item's move refusal when it is dropped on a target
	// the refusal names
	onRefuse?: (message: string) => void
}

const useSidebarDraggableStore = defineStore("sidebar-draggable", () => {
	const draggedElem = ref<{
		wrapper: HTMLElement
		item: SidebarItem
	} | null>(null)
	const dragTarget = ref<{
		trigger: "top-edge" | "item"
		triggerId: string
		parentId: string | null
		insertBeforeId: string | null // null indicates the very top
	} | null>(null)

	// we need this to ensure that we aren't highlighting the edge and
	// the item at the same time.
	// The value is the ID of the trigger.
	const edgeDraggedOn = ref<string | null>(null)
	// the hovered target that the dragged item refuses. Dropping on it
	// reports the refusal instead of moving the item.
	const dropRefusal = ref<{ triggerId: string; message: string } | null>(null)

	function updateDraggedElem(
		v: {
			wrapper: HTMLElement
			item: SidebarItem
		} | null,
	) {
		draggedElem.value = v
	}

	function updateDragTarget(
		v: {
			trigger: "top-edge" | "item"
			triggerId: string
			parentId: string | null
			insertBeforeId: string | null
		} | null,
	) {
		dragTarget.value = v
	}

	function resetDragTarget(triggerId: string, trigger: "top-edge" | "item") {
		if (
			dragTarget.value?.triggerId === triggerId &&
			dragTarget.value.trigger === trigger
		) {
			dragTarget.value = null
		}
	}

	function updateEdgeDraggedOn(v: string | null) {
		edgeDraggedOn.value = v
	}

	function resetEdgeDraggedOn(triggerId: string) {
		if (edgeDraggedOn.value === triggerId) {
			edgeDraggedOn.value = null
		}
	}

	function updateDropRefusal(v: { triggerId: string; message: string } | null) {
		dropRefusal.value = v
	}

	function resetDropRefusal(triggerId: string) {
		if (dropRefusal.value?.triggerId === triggerId) {
			dropRefusal.value = null
		}
	}

	return {
		draggedElem,
		updateDraggedElem,
		dragTarget,
		updateDragTarget,
		resetDragTarget,
		edgeDraggedOn,
		updateEdgeDraggedOn,
		resetEdgeDraggedOn,
		dropRefusal,
		updateDropRefusal,
		resetDropRefusal,
	}
})

export function useSidebarDraggable(
	elem: MaybeRef<HTMLElement | null | undefined>,
	elemSidebarItem: MaybeRefOrGetter<SidebarItem & { parentId: string | null }>,
	topEdgeElem: MaybeRef<HTMLElement | null | undefined>,
	wrapperElem: MaybeRefOrGetter<HTMLElement | null | undefined>,
	onConfirm: (data: {
		targetParentId: string | null
		targetInsertBeforeId: string | null
	}) => void,
	opts: SidebarDraggableOptions,
) {
	const store = useSidebarDraggableStore()
	let dragFirstPosition: Position | null = null

	const { x, y } = useDraggable(elem, {
		disabled: opts.disabled,
		axis: "both",
		onMove: (pos) => {
			if (!dragFirstPosition) {
				dragFirstPosition = pos
				// these classes restyle the whole page, which is slow on a long
				// document. A click never moves, so it never pays for them.
				document.documentElement.classList.add(
					cn("select-none!"),
					cn("[&_*]:select-none!"),
				)
				return
			}

			if (store.draggedElem) {
				return
			}

			if (Math.abs(dragFirstPosition.y - pos.y) < (opts.minDistance ?? 0)) {
				return
			}

			store.updateDraggedElem({
				// eslint-disable-next-line @typescript-eslint/no-non-null-assertion -- dragging can only start from a mounted item, so its wrapper is set
				wrapper: toValue(wrapperElem)!,
				item: toValue(elemSidebarItem),
			})
			// nothing under the pointer reacts to it while a drag runs, so other
			// rows keep still. Drop targets come from the pointer position, not
			// from pointer events.
			document.documentElement.classList.add(
				cn("cursor-grabbing!"),
				cn("[&_*]:cursor-grabbing!"),
				cn("[&_*]:pointer-events-none!"),
			)
		},
		onEnd: () => {
			if (store.dragTarget) {
				onConfirm({
					targetParentId: store.dragTarget.parentId,
					targetInsertBeforeId: store.dragTarget.insertBeforeId,
				})
			} else if (store.dropRefusal) {
				opts.onRefuse?.(store.dropRefusal.message)
			}

			dragFirstPosition = null
			store.updateDraggedElem(null)
			store.updateDragTarget(null)
			store.updateEdgeDraggedOn(null)
			store.updateDropRefusal(null)
			document.documentElement.classList.remove(
				cn("select-none!"),
				cn("[&_*]:select-none!"),
				cn("cursor-grabbing!"),
				cn("[&_*]:cursor-grabbing!"),
				cn("[&_*]:pointer-events-none!"),
			)
		},
	})
	const elemBounds = useElementBounding(elem)
	const elemMouse = useMouseInElement(elem, {
		handleOutside: false,
	})
	const topEdgeElemMouse = useMouseInElement(topEdgeElem, {
		handleOutside: false,
	})
	const canDragOn = computed(() => {
		return (
			store.draggedElem !== null &&
			toValue(elemSidebarItem).id !== store.draggedElem.item.id &&
			toValue(elemSidebarItem).dragGroup === store.draggedElem.item.dragGroup &&
			toValue(opts.noopFor) !== store.draggedElem.item.id &&
			!isValidDescendent(store.draggedElem.wrapper, toValue(elem))
		)
	})
	const isItemHovered = computed(() => {
		return (
			store.draggedElem !== null &&
			!elemMouse.isOutside.value &&
			store.edgeDraggedOn === null &&
			// a drop on the row itself nests, so a row that takes no children
			// is no target for one — its edge still is, and a drop there
			// reorders rather than nests
			toValue(elemSidebarItem).acceptsChildren &&
			canDragOn.value
		)
	})
	const isTopEdgeHovered = computed(() => {
		return (
			store.draggedElem !== null &&
			!topEdgeElemMouse.isOutside.value &&
			store.edgeDraggedOn !== null &&
			canDragOn.value
		)
	})
	const hoveredRefusal = computed(() => {
		if (isItemHovered.value) {
			return moveRefusal(toValue(elemSidebarItem).id)
		}

		if (isTopEdgeHovered.value) {
			return moveRefusal(toValue(elemSidebarItem).parentId)
		}

		return null
	})
	const isItemDraggedOn = computed(
		() => isItemHovered.value && hoveredRefusal.value === null,
	)
	const isTopEdgeDraggedOn = computed(
		() => isTopEdgeHovered.value && hoveredRefusal.value === null,
	)

	// we need to have an additional ref/check for edges, because
	// edges and normal items can be dragged on at the same time.
	watch(
		() => !topEdgeElemMouse.isOutside.value,
		(newV, oldV) => {
			const item = toValue(elemSidebarItem)

			if (newV && !oldV) {
				store.updateEdgeDraggedOn(item.id)
			} else if (!newV && oldV) {
				store.resetEdgeDraggedOn(item.id)
			}
		},
	)

	watch(
		() => isItemDraggedOn.value && !isTopEdgeDraggedOn.value,
		(newV, oldV) => {
			const item = toValue(elemSidebarItem)

			if (newV && !oldV) {
				store.updateDragTarget({
					trigger: "item",
					triggerId: item.id,
					parentId: item.id,
					insertBeforeId: null,
				})
			} else if (!newV && oldV) {
				store.resetDragTarget(item.id, "item")
			}
		},
	)

	watch(isTopEdgeDraggedOn, (newV, oldV) => {
		const item = toValue(elemSidebarItem)

		if (newV && !oldV) {
			store.updateDragTarget({
				trigger: "top-edge",
				triggerId: item.id,
				parentId: item.parentId,
				insertBeforeId: item.id,
			})
		} else if (!newV && oldV) {
			store.resetDragTarget(item.id, "top-edge")
		}
	})

	watch(hoveredRefusal, (message) => {
		const item = toValue(elemSidebarItem)

		if (message) {
			store.updateDropRefusal({ triggerId: item.id, message: message })
		} else {
			store.resetDropRefusal(item.id)
		}
	})

	function moveRefusal(parentId: string | null) {
		return store.draggedElem?.item.moveRefusal?.(parentId) ?? null
	}

	return {
		isDraggingGlobal: computed(() => {
			return store.draggedElem !== null
		}),
		isDraggingSelf: computed(() => {
			return store.draggedElem?.item.id === toValue(elemSidebarItem).id
		}),
		draggedGhostStyle: computed<CSSProperties>(() => {
			if (store.draggedElem?.item.id !== toValue(elemSidebarItem).id) {
				return {}
			}

			return {
				top: `${y.value}px`,
				left: `${x.value}px`,
				width: `${elemBounds.width.value}px`,
				height: `${elemBounds.height.value}px`,
			}
		}),
		isItemDraggedOn,
		isTopEdgeDraggedOn,
	}
}
