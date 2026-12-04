import type { Editor, JSONContent } from "@tiptap/core"
import type { Node as PMNode } from "@tiptap/pm/model"
import { EditorState, TextSelection, type Transaction } from "@tiptap/pm/state"
import type { VueWrapper } from "@vue/test-utils"
import { DOMWrapper, enableAutoUnmount, flushPromises } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { DropdownMenuContent } from "#layers/ui/app/components/shadcn/ui/dropdown-menu"
import {
	clearTeleportedOverlays,
	emitFrom,
	menuItem,
	openTooltipText,
	t,
} from "~/components/test-helpers"
import { mountNodeViewUnderTooltipProvider } from "../../test-helpers/node-view"
import { DiffStatus } from "../../diff/position-map"
import TableView from "./TableView.vue"
import { tableJSON, tableSchema } from "./test-helpers"

// the row or column a menu highlights, and the line marking a drop
const HIGHLIGHT = ".bg-drag-target\\/20, .bg-destructive\\/10"
const DROP_LINE = ".rounded-full.bg-drag-target"
// the marker of a column whose alignment changed
const ALIGN_MARKER = ".bg-muted.rounded-md"
// the copy of the dragged row or column that follows the pointer
const GHOST = ".opacity-75"

// the width the stubbed scroll box shows
const SCROLLER_WIDTH = 200

// every row is this tall and every column this wide in the stubbed layout
const ROW_HEIGHT = 40
const COLUMN_WIDTH = 100

// the node view, the editor stand-in it was handed and what that editor
// recorded
interface Mounted {
	wrapper: VueWrapper
	dispatch: ReturnType<typeof vi.fn>
	focus: ReturnType<typeof vi.fn>
	on: ReturnType<typeof vi.fn>
	off: ReturnType<typeof vi.fn>
	doc: () => PMNode
	setNode: (node: PMNode) => Promise<void>
}

// an open menu keeps its overlay in <body> and its listeners on the
// window until its view is gone
enableAutoUnmount(afterEach)

// the editable flag is a shared cookie state, the editor store is
// app-wide and the menus are teleported into a shared <body>, so these
// tests cannot interleave
describe("<TableView>", { concurrent: false }, () => {
	beforeEach(() => {
		useEditorMeta().setEditable(true)
		useEditorMeta().updateLock(false)
		useEditorStore().setReviewableDiffActive(false)
	})

	beforeEach(clearTeleportedOverlays)

	it("identifies the wrapper by the table's uid and diff status", async ({
		expect,
	}) => {
		const { wrapper } = await mountTable({ diffStatus: DiffStatus.Modified })

		const root = wrapper.get("[data-node-view-wrapper]")

		expect.soft(root.attributes("id")).toBe("table")
		expect.soft(root.attributes("data-uid")).toBe("table")
		expect.soft(root.attributes("data-diff-status")).toBe(DiffStatus.Modified)
	})

	it("gives each column its minimum width", async ({ expect }) => {
		const { wrapper } = await mountTable()

		expect(wrapper.get("table").attributes("style")).toContain(
			"min-width: 15rem",
		)
	})

	it("fills the header row while the table is not added as a whole", async ({
		expect,
	}) => {
		const { wrapper } = await mountTable()

		expect(wrapper.get("table").classes()).toContain("[&_th]:bg-muted")
	})

	it("drops the header fill when the table was added as a whole", async ({
		expect,
	}) => {
		const { wrapper } = await mountTable({ diffStatus: DiffStatus.Added })

		expect(wrapper.get("table").classes()).not.toContain("[&_th]:bg-muted")
	})

	it("moves the column handle with the sideways scroll", async ({ expect }) => {
		const { wrapper } = await mountTable()
		await hover(wrapper, 1, 0)
		const scroller = wrapper.get(".overflow-x-auto")
		;(scroller.element as HTMLElement).scrollLeft = 20

		await scroller.trigger("scroll")

		expect(columnHandle(wrapper)?.attributes("style")).toContain("left: 30px")
	})

	it("hides the column handle while its column is scrolled out of view", async ({
		expect,
	}) => {
		const { wrapper } = await mountTable()
		await hover(wrapper, 1, 0)
		const scroller = wrapper.get(".overflow-x-auto")
		;(scroller.element as HTMLElement).scrollLeft = 60

		await scroller.trigger("scroll")

		expect(columnHandle(wrapper)).toBeUndefined()
	})

	it("measures an added column once the editor has written its cells", async ({
		expect,
	}) => {
		const { wrapper, on, setNode } = await mountTable()
		await setNode(
			tableSchema
				.nodeFromJSON(
					tableJSON(
						["h", "r1", "r2"],
						["a", "b", "c"],
						[
							["Service", "Team", ""],
							["a1", "b1", ""],
							["c2", "d2", ""],
						],
					),
				)
				.child(0),
		)
		for (const row of wrapper.findAll("tr")) {
			row.element.appendChild(document.createElement("td"))
			for (const [column, cell] of Array.from(row.element.children).entries()) {
				cell.getBoundingClientRect = () => new DOMRect(column * 60, 0, 60, 40)
			}
		}

		endTransaction(on)
		await hover(wrapper, 1, 1)

		expect(columnHandle(wrapper)?.attributes("style")).toContain("left: 90px")
	})

	describe("when a column's alignment changed", () => {
		it("marks the change at the end of the column's header cell", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable({
				diffStatus: DiffStatus.Modified,
				prepare: alignHeader(null, "center"),
			})
			const marker = wrapper.get(ALIGN_MARKER)

			expect.soft(marker.text()).toBe(
				t("editor.table.diff.align-change", {
					from: t("editor.table.column-menu.align-left"),
					to: t("editor.table.column-menu.align-center"),
				}),
			)
			// the stubbed cells have no inner width, so the header cell ends
			// where it starts
			expect
				.soft(marker.attributes("style"))
				.toContain(`left: calc(${String(COLUMN_WIDTH)}px - 0.5rem)`)
			expect.soft(marker.classes()).toContain("-translate-x-full")
			expect.soft(marker.find(".bg-diff-removed").exists()).toBe(true)
			expect.soft(marker.find(".bg-diff-added").exists()).toBe(true)
		})

		it("explains the change in a tooltip with the alignments in bold", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable({
				diffStatus: DiffStatus.Modified,
				prepare: alignHeader("center", "right"),
			})

			await wrapper.get(ALIGN_MARKER).trigger("focus")
			await flushPromises()

			expect.soft(openTooltipText(wrapper)).toBe(
				t("editor.table.diff.align-change", {
					from: t("editor.table.column-menu.align-center"),
					to: t("editor.table.column-menu.align-right"),
				}),
			)
			expect
				.soft(
					Array.from(
						document.body.querySelectorAll(
							"[data-slot='tooltip-content'] .font-semibold",
						),
						(bold) => bold.textContent,
					),
				)
				.toEqual([
					t("editor.table.column-menu.align-center"),
					t("editor.table.column-menu.align-right"),
				])
		})

		it("marks it at the start once the column lines up at the end", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable({
				diffStatus: DiffStatus.Modified,
				prepare: alignHeader("center", "right"),
			})

			const marker = wrapper.get(ALIGN_MARKER)

			expect
				.soft(marker.attributes("style"))
				.toContain(`left: calc(${String(COLUMN_WIDTH)}px + 0.5rem)`)
			expect.soft(marker.classes()).not.toContain("-translate-x-full")
		})

		it("marks nothing when the old cell has the same alignment", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable({
				diffStatus: DiffStatus.Modified,
				prepare: alignHeader("right", "right"),
			})

			expect(wrapper.find(ALIGN_MARKER).exists()).toBe(false)
		})
	})

	it("listens to the editor for the caret and stops on unmount", async ({
		expect,
	}) => {
		const { wrapper, on, off } = await mountTable()

		wrapper.unmount()

		expect
			.soft(on.mock.calls.map(([name]) => name as string))
			.toEqual(["transaction", "focus", "blur"])
		expect
			.soft(off.mock.calls.map(([name]) => name as string))
			.toEqual(["transaction", "focus", "blur"])
	})

	it("shows the row and column handles of the hovered body cell", async ({
		expect,
	}) => {
		const { wrapper } = await mountTable()

		await hover(wrapper, 2, 1)

		expect.soft(rowHandle(wrapper)?.exists()).toBe(true)
		expect.soft(columnHandle(wrapper)?.exists()).toBe(true)
	})

	it("shows only the column handle for a header cell", async ({ expect }) => {
		const { wrapper } = await mountTable()

		await hover(wrapper, 0, 1)

		expect.soft(rowHandle(wrapper)).toBeUndefined()
		expect.soft(columnHandle(wrapper)?.exists()).toBe(true)
	})

	it("follows a pointer that the table appeared under", async ({ expect }) => {
		const { wrapper } = await mountTable()

		await wrapper.findAll("tr")[2]?.findAll("td")[0]?.trigger("pointerover")

		expect(rowHandle(wrapper)?.exists()).toBe(true)
	})

	it("ignores a pointer over something other than a cell", async ({
		expect,
	}) => {
		const { wrapper } = await mountTable()

		await wrapper.get("table").trigger("pointermove")

		expect(columnHandle(wrapper)).toBeUndefined()
	})

	it("shows the handles of the cell holding the caret", async ({ expect }) => {
		const { wrapper } = await mountTable({ caret: "b1", focused: true })

		expect.soft(rowHandle(wrapper)?.exists()).toBe(true)
		expect.soft(columnHandle(wrapper)?.exists()).toBe(true)
	})

	it("hides the handles once the pointer leaves the table", async ({
		expect,
	}) => {
		const { wrapper } = await mountTable()
		await hover(wrapper, 2, 1)

		await wrapper.get("[data-node-view-wrapper]").trigger("pointerleave")

		expect(columnHandle(wrapper)).toBeUndefined()
	})

	it("offers no handles in read mode", async ({ expect }) => {
		useEditorMeta().setEditable(false)
		const { wrapper } = await mountTable()

		await hover(wrapper, 2, 1)

		expect.soft(columnHandle(wrapper)).toBeUndefined()
		expect.soft(wrapper.findAll("button")).toHaveLength(0)
	})

	it("offers no handles while the changes are shown", async ({ expect }) => {
		useEditorStore().setReviewableDiffActive(true)
		const { wrapper } = await mountTable()

		await hover(wrapper, 2, 1)

		expect.soft(columnHandle(wrapper)).toBeUndefined()
		expect.soft(wrapper.findAll("button")).toHaveLength(0)
	})

	it("changes nothing once the table has left the document", async ({
		expect,
	}) => {
		const { wrapper, dispatch } = await mountTable({ detached: true })
		await openMenu(wrapper, "row", 1)

		menuItem(t("editor.table.row-menu.insert-below")).click()
		await flushPromises()

		expect(dispatch).not.toHaveBeenCalled()
	})

	describe("when a row menu is open", () => {
		it.for([
			{
				name: "inserts a row above",
				item: "editor.table.row-menu.insert-above",
				expected: [
					["Service", "Team"],
					["", ""],
					["a1", "b1"],
					["c2", "d2"],
				],
			},
			{
				name: "inserts a row below",
				item: "editor.table.row-menu.insert-below",
				expected: [
					["Service", "Team"],
					["a1", "b1"],
					["", ""],
					["c2", "d2"],
				],
			},
			{
				name: "moves the row down",
				item: "editor.table.row-menu.move-down",
				expected: [
					["Service", "Team"],
					["c2", "d2"],
					["a1", "b1"],
				],
			},
			{
				name: "deletes the row",
				item: "editor.table.row-menu.delete",
				expected: [
					["Service", "Team"],
					["c2", "d2"],
				],
			},
		])("$name", async ({ item, expected }, { expect }) => {
			const { wrapper, dispatch, doc } = await mountTable()
			await openMenu(wrapper, "row", 1)

			menuItem(t(item)).click()
			await flushPromises()

			expect.soft(dispatch).toHaveBeenCalledOnce()
			expect.soft(texts(doc())).toEqual(expected)
		})

		it("moves the row up", async ({ expect }) => {
			const { wrapper, doc } = await mountTable()
			await openMenu(wrapper, "row", 2)

			menuItem(t("editor.table.row-menu.move-up")).click()
			await flushPromises()

			expect(texts(doc())[1]).toEqual(["c2", "d2"])
		})

		it.for([
			{ name: "cannot move the first body row up", row: 1, item: "move-up" },
			{ name: "cannot move the last row down", row: 2, item: "move-down" },
		])("$name", async ({ row, item }, { expect }) => {
			const { wrapper } = await mountTable()

			await openMenu(wrapper, "row", row)

			expect(
				menuItem(t(`editor.table.row-menu.${item}`)).hasAttribute(
					"data-disabled",
				),
			).toBe(true)
		})

		it("tints each cell of the row, red over Delete", async ({ expect }) => {
			const { wrapper } = await mountTable()
			await openMenu(wrapper, "row", 1)

			menuItem(t("editor.table.row-menu.delete")).dispatchEvent(
				new PointerEvent("pointerenter"),
			)
			await nextTick()

			const marks = wrapper.findAll(HIGHLIGHT)
			expect.soft(marks).toHaveLength(2)
			expect.soft(marks[0]?.classes()).toContain("bg-destructive/10")
			expect
				.soft(marks.map((mark) => mark.attributes("style")))
				.toEqual([
					`top: ${String(ROW_HEIGHT)}px; left: 0px; width: 0px; height: 0px;`,
					`top: ${String(ROW_HEIGHT)}px; left: ${String(COLUMN_WIDTH)}px; width: 0px; height: 0px;`,
				])
		})

		it("turns the highlight back to blue once the pointer leaves Delete", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable()
			await openMenu(wrapper, "row", 1)
			const deleteItem = menuItem(t("editor.table.row-menu.delete"))
			deleteItem.dispatchEvent(new PointerEvent("pointerenter"))

			deleteItem.dispatchEvent(new PointerEvent("pointerleave"))
			await nextTick()

			expect(highlight(wrapper).classes()).toContain("bg-drag-target/20")
		})

		it("hands focus back to the editor when it closes", async ({ expect }) => {
			const { wrapper, focus } = await mountTable()
			await openMenu(wrapper, "row", 1)
			const event = new Event("focus.autoFocusOnUnmount", { cancelable: true })

			emitFrom(wrapper, DropdownMenuContent, "closeAutoFocus", event)

			expect.soft(event.defaultPrevented).toBe(true)
			expect.soft(focus).toHaveBeenCalledWith(undefined, {
				scrollIntoView: false,
			})
		})

		it("closes when someone else adds a row", async ({ expect }) => {
			const { wrapper, on, setNode } = await mountTable()
			await openMenu(wrapper, "row", 1)
			expect(rowHandle(wrapper)?.attributes("aria-expanded")).toBe("true")

			await setNode(
				tableNode(
					["h", "x", "r1", "r2"],
					[
						["Service", "Team"],
						["x1", "y1"],
						["a1", "b1"],
						["c2", "d2"],
					],
				),
			)
			endTransaction(on)
			await flushPromises()

			expect(rowHandle(wrapper)?.attributes("aria-expanded")).toBe("false")
		})

		it("stays open when someone else types in a cell", async ({ expect }) => {
			const { wrapper, on, setNode } = await mountTable()
			await openMenu(wrapper, "row", 1)

			await setNode(
				tableNode(
					["h", "r1", "r2"],
					[
						["Service", "Team"],
						["a1!", "b1"],
						["c2", "d2"],
					],
				),
			)
			endTransaction(on)
			await flushPromises()

			expect(rowHandle(wrapper)?.attributes("aria-expanded")).toBe("true")
		})
	})

	describe("when a column menu is open", () => {
		it.for([
			{
				name: "inserts a column left",
				item: "editor.table.column-menu.insert-left",
				expected: ["", "Service", "Team"],
			},
			{
				name: "inserts a column right",
				item: "editor.table.column-menu.insert-right",
				expected: ["Service", "", "Team"],
			},
			{
				name: "moves the column right",
				item: "editor.table.column-menu.move-right",
				expected: ["Team", "Service"],
			},
			{
				name: "deletes the column",
				item: "editor.table.column-menu.delete",
				expected: ["Team"],
			},
		])("$name", async ({ item, expected }, { expect }) => {
			const { wrapper, doc } = await mountTable()
			await openMenu(wrapper, "column", 0)

			menuItem(t(item)).click()
			await flushPromises()

			expect(texts(doc())[0]).toEqual(expected)
		})

		it("aligns every cell of the column", async ({ expect }) => {
			const { wrapper, doc } = await mountTable()
			await openMenu(wrapper, "column", 1)
			menuItem(t("editor.table.column-menu.align")).click()
			await flushPromises()

			menuItem(t("editor.table.column-menu.align-center")).click()
			await flushPromises()

			expect(aligns(doc())).toEqual([
				[null, "center"],
				[null, "center"],
				[null, "center"],
			])
		})

		it("moves the column left", async ({ expect }) => {
			const { wrapper, doc } = await mountTable()
			await openMenu(wrapper, "column", 1)

			menuItem(t("editor.table.column-menu.move-left")).click()
			await flushPromises()

			expect(texts(doc())[0]).toEqual(["Team", "Service"])
		})

		it.for([
			{
				name: "cannot move the first column left",
				column: 0,
				item: "move-left",
			},
			{
				name: "cannot move the last column right",
				column: 1,
				item: "move-right",
			},
		])("$name", async ({ column, item }, { expect }) => {
			const { wrapper } = await mountTable()

			await openMenu(wrapper, "column", column)

			expect(
				menuItem(t(`editor.table.column-menu.${item}`)).hasAttribute(
					"data-disabled",
				),
			).toBe(true)
		})

		it("previews the column delete in red", async ({ expect }) => {
			const { wrapper } = await mountTable()
			await openMenu(wrapper, "column", 1)

			menuItem(t("editor.table.column-menu.delete")).dispatchEvent(
				new FocusEvent("focus"),
			)
			await nextTick()

			const mark = highlight(wrapper)
			expect.soft(mark.classes()).toContain("bg-destructive/10")
			expect
				.soft(mark.attributes("style"))
				.toContain(`left: ${String(COLUMN_WIDTH)}px`)
		})
	})

	describe("when a handle is dragged", () => {
		it("moves the column to the border nearest the pointer", async ({
			expect,
		}) => {
			const { wrapper, dispatch, doc } = await mountTable()
			await hover(wrapper, 1, 0)
			press(columnHandle(wrapper), 50, 0)

			window.dispatchEvent(pointer("pointermove", 190, 0))
			window.dispatchEvent(pointer("pointerup", 190, 0))
			await flushPromises()

			expect.soft(dispatch).toHaveBeenCalledOnce()
			expect.soft(texts(doc())[0]).toEqual(["Team", "Service"])
		})

		it("moves the row to the border nearest the pointer", async ({
			expect,
		}) => {
			const { wrapper, doc } = await mountTable()
			await hover(wrapper, 2, 0)
			press(rowHandle(wrapper), 0, 100)

			window.dispatchEvent(pointer("pointermove", 0, 45))
			window.dispatchEvent(pointer("pointerup", 0, 45))
			await flushPromises()

			expect(texts(doc())[1]).toEqual(["c2", "d2"])
		})

		it("centres the line on the border it drops at", async ({ expect }) => {
			const { wrapper } = await mountTable()
			await hover(wrapper, 2, 0)
			press(rowHandle(wrapper), 0, 100)

			window.dispatchEvent(pointer("pointermove", 0, 45))
			await nextTick()

			expect(wrapper.get(DROP_LINE).attributes("style")).toContain(
				`top: ${String(ROW_HEIGHT - 1.5)}px`,
			)
		})

		it("keeps the line at the table's end inside its edge and highlights nothing", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable()
			await hover(wrapper, 1, 0)
			press(columnHandle(wrapper), 50, 0)

			window.dispatchEvent(pointer("pointermove", 190, 0))
			await nextTick()

			expect.soft(wrapper.find(HIGHLIGHT).exists()).toBe(false)
			expect
				.soft(wrapper.get(DROP_LINE).attributes("style"))
				.toContain(`left: ${String(2 * COLUMN_WIDTH - 3)}px`)
		})

		it("hangs a copy of the dragged column from the pointer", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable()
			await hover(wrapper, 1, 1)
			press(columnHandle(wrapper), 150, 0)

			window.dispatchEvent(pointer("pointermove", 60, 30))
			await flushPromises()
			const ghost = ghostElem()

			expect.soft(ghost.attributes("style")).toContain("left: 60px")
			expect.soft(ghost.attributes("style")).toContain("top: 30px")
			expect.soft(ghost.classes()).toContain("-translate-x-1/2")
			expect
				.soft(ghost.attributes("style"))
				.toContain(`width: ${String(COLUMN_WIDTH)}px`)
			expect
				.soft(ghost.findAll("tr").map((row) => row.text()))
				.toEqual(["Team", "b1", "d2"])
			expect
				.soft(ghost.findAll("tr").map((row) => row.attributes("style")))
				.toEqual(Array(3).fill(`height: ${String(ROW_HEIGHT)}px;`))
		})

		it("shows a copy of the dragged row as wide as the table", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable()
			await hover(wrapper, 2, 0)
			press(rowHandle(wrapper), 0, 100)

			window.dispatchEvent(pointer("pointermove", 0, 45))
			await flushPromises()
			const ghost = ghostElem()

			expect.soft(ghost.classes()).toContain("-translate-y-1/2")
			expect
				.soft(ghost.attributes("style"))
				.toContain(`width: ${String(2 * COLUMN_WIDTH)}px`)
			expect
				.soft(ghost.findAll("td").map((cell) => cell.text()))
				.toEqual(["c2", "d2"])
		})

		it("drops a press that has not moved yet when someone else adds a row", async ({
			expect,
		}) => {
			const { wrapper, on, setNode, dispatch } = await mountTable()
			await hover(wrapper, 2, 0)
			press(rowHandle(wrapper), 0, 100)

			await setNode(
				tableNode(
					["h", "x", "r1", "r2"],
					[
						["Service", "Team"],
						["x1", "y1"],
						["a1", "b1"],
						["c2", "d2"],
					],
				),
			)
			endTransaction(on)
			window.dispatchEvent(pointer("pointermove", 0, 45))
			window.dispatchEvent(pointer("pointerup", 0, 45))
			await flushPromises()

			expect.soft(dispatch).not.toHaveBeenCalled()
			expect.soft(document.body.querySelector(GHOST)).toBeNull()
		})

		it("stops when someone else removes a row", async ({ expect }) => {
			const { wrapper, on, setNode, dispatch } = await mountTable()
			await hover(wrapper, 1, 0)
			press(rowHandle(wrapper), 0, 60)
			window.dispatchEvent(pointer("pointermove", 0, 110))
			await flushPromises()

			await setNode(
				tableNode(
					["h", "r1"],
					[
						["Service", "Team"],
						["a1", "b1"],
					],
				),
			)
			endTransaction(on)
			window.dispatchEvent(pointer("pointerup", 0, 110))
			await flushPromises()

			expect.soft(dispatch).not.toHaveBeenCalled()
			expect.soft(document.body.querySelector(GHOST)).toBeNull()
		})

		it("removes the copy once the drag ends", async ({ expect }) => {
			const { wrapper } = await mountTable()
			await hover(wrapper, 1, 0)
			press(columnHandle(wrapper), 50, 0)
			window.dispatchEvent(pointer("pointermove", 190, 0))
			await flushPromises()

			window.dispatchEvent(pointer("pointerup", 190, 0))
			await flushPromises()

			expect(document.body.querySelector(GHOST)).toBeNull()
		})

		it("draws no line over the dragged row's own place", async ({ expect }) => {
			const { wrapper, dispatch } = await mountTable()
			await hover(wrapper, 1, 0)
			press(rowHandle(wrapper), 0, 60)

			window.dispatchEvent(pointer("pointermove", 0, 70))
			await nextTick()
			const line = wrapper.find(DROP_LINE).exists()
			window.dispatchEvent(pointer("pointerup", 0, 70))
			await flushPromises()

			expect.soft(line).toBe(false)
			expect.soft(dispatch).not.toHaveBeenCalled()
		})

		it("treats a press that barely moves as a click", async ({ expect }) => {
			const { wrapper, dispatch } = await mountTable()
			await hover(wrapper, 1, 0)
			press(columnHandle(wrapper), 50, 0)

			window.dispatchEvent(pointer("pointermove", 52, 1))
			window.dispatchEvent(pointer("pointerup", 52, 1))
			await flushPromises()

			expect.soft(wrapper.find(DROP_LINE).exists()).toBe(false)
			expect.soft(dispatch).not.toHaveBeenCalled()
		})

		it("keeps the click that ends a drag from opening the menu", async ({
			expect,
		}) => {
			const { wrapper } = await mountTable()
			await hover(wrapper, 1, 0)
			const handle = columnHandle(wrapper)
			press(handle, 50, 0)
			window.dispatchEvent(pointer("pointermove", 190, 0))
			window.dispatchEvent(pointer("pointerup", 190, 0))

			await handle?.trigger("click")
			await flushPromises()

			expect(document.body.querySelectorAll("[role^='menuitem']")).toHaveLength(
				0,
			)
		})

		it("drops nothing when the browser cancels the press", async ({
			expect,
		}) => {
			const { wrapper, dispatch } = await mountTable()
			await hover(wrapper, 1, 0)
			press(columnHandle(wrapper), 50, 0)
			window.dispatchEvent(pointer("pointermove", 190, 0))

			window.dispatchEvent(pointer("pointercancel", 190, 0))
			window.dispatchEvent(pointer("pointerup", 190, 0))
			await flushPromises()

			expect(dispatch).not.toHaveBeenCalled()
		})

		it("ignores a press with another button", async ({ expect }) => {
			const { wrapper, dispatch } = await mountTable()
			await hover(wrapper, 1, 0)
			columnHandle(wrapper)?.element.dispatchEvent(
				new PointerEvent("pointerdown", {
					bubbles: true,
					cancelable: true,
					button: 2,
				}),
			)

			window.dispatchEvent(pointer("pointermove", 190, 0))
			window.dispatchEvent(pointer("pointerup", 190, 0))
			await flushPromises()

			expect(dispatch).not.toHaveBeenCalled()
		})
	})
})

// mountTable mounts the view over a two-column table with a header row
// and two body rows, then fills its body with the rows the editor would
// render, measured on a fixed grid
async function mountTable(
	options: {
		diffStatus?: DiffStatus
		caret?: string
		focused?: boolean
		detached?: boolean
		// changes the table's JSON before the view mounts
		prepare?: (json: JSONContent) => void
	} = {},
): Promise<Mounted> {
	const json = tableJSON(
		["h", "r1", "r2"],
		["a", "b"],
		[
			["Service", "Team"],
			["a1", "b1"],
			["c2", "d2"],
		],
	)
	json.attrs = { ...json.attrs, diffStatus: options.diffStatus ?? null }
	options.prepare?.(json)
	const start = tableSchema.nodeFromJSON({ type: "doc", content: [json] })
	let state = EditorState.create({
		doc: start,
		selection: TextSelection.create(start, caretPos(start, options.caret)),
	})
	const dispatch = vi.fn((tr: Transaction) => {
		state = state.apply(tr)
	})
	const focus = vi.fn()
	const on = vi.fn()
	const off = vi.fn()
	const editor = {
		get state() {
			return state
		},
		view: { dispatch: dispatch },
		commands: { focus: focus },
		isFocused: options.focused ?? false,
		on: on,
		off: off,
	} as unknown as Editor

	// the provider renders the view again when node changes, because the
	// getter reads the ref on every render
	const node = shallowRef(start.child(0))
	const wrapper = await mountNodeViewUnderTooltipProvider(TableView, {
		editor: editor,
		get node() {
			return node.value
		},
		getPos: () => (options.detached ? undefined : 0),
	})
	const setNode = async (next: PMNode) => {
		node.value = next
		await nextTick()
	}
	renderRows(wrapper, start.child(0))
	// a fresh but equal node makes the view measure the rows once its
	// transaction ends
	await setNode(tableSchema.nodeFromJSON(start.child(0).toJSON()))
	endTransaction(on)
	await flushPromises()

	return {
		wrapper,
		dispatch,
		focus,
		on,
		off,
		doc: () => state.doc,
		setNode,
	}
}

// tableNode builds the test table with the given rows over its two
// columns
function tableNode(rowIds: string[], texts: string[][]): PMNode {
	return tableSchema.nodeFromJSON(tableJSON(rowIds, ["a", "b"], texts))
}

// alignHeader gives the second column's header cell the alignment to, and
// an old cell with the alignment from
function alignHeader(from: string | null, to: string | null) {
	return (json: JSONContent) => {
		const header = json.content?.[0]?.content?.[1]
		if (header) {
			header.attrs = {
				...header.attrs,
				align: to,
				oldNode: { ...header, attrs: { ...header.attrs, align: from } },
			}
		}
	}
}

function caretPos(doc: PMNode, text: string | undefined): number {
	let found = 1

	doc.descendants((node, pos) => {
		if (text && node.isText && node.text === text) {
			found = pos + 1
		}

		return true
	})

	return found
}

// renderRows builds the rows tiptap would render into the view's tbody,
// each with a layout box on the fixed grid
function renderRows(wrapper: VueWrapper, table: PMNode) {
	const tableElem = wrapper.get("table").element as HTMLTableElement
	const body = wrapper.get("tbody").element
	stubRect(tableElem, 0, 0, table.firstChild?.childCount ?? 0, table.childCount)
	Object.defineProperty(
		wrapper.get(".overflow-x-auto").element,
		"clientWidth",
		{
			value: SCROLLER_WIDTH,
		},
	)

	table.forEach((row, _, rowIndex) => {
		const rowElem = document.createElement("tr")
		stubRect(rowElem, 0, rowIndex, row.childCount, 1)

		row.forEach((cell, __, columnIndex) => {
			const cellElem = document.createElement(rowIndex === 0 ? "th" : "td")
			cellElem.textContent = cell.textContent
			stubRect(cellElem, columnIndex, rowIndex, 1, 1)
			rowElem.appendChild(cellElem)
		})

		body.appendChild(rowElem)
	})
}

// endTransaction runs what the view does once the editor has applied a
// transaction
function endTransaction(on: ReturnType<typeof vi.fn>) {
	const call = on.mock.calls.find(([name]) => name === "transaction")
	;(call?.[1] as () => void)()
}

function stubRect(
	element: Element,
	column: number,
	row: number,
	columns: number,
	rows: number,
) {
	element.getBoundingClientRect = () =>
		new DOMRect(
			column * COLUMN_WIDTH,
			row * ROW_HEIGHT,
			columns * COLUMN_WIDTH,
			rows * ROW_HEIGHT,
		)
}

async function hover(wrapper: VueWrapper, row: number, column: number) {
	const cell = wrapper.findAll("tr")[row]?.findAll("td, th")[column]
	await cell?.trigger("pointermove")
}

function handle(wrapper: VueWrapper, key: string) {
	return wrapper
		.findAll("button")
		.find((button) => button.text().includes(t(key)))
}

function rowHandle(wrapper: VueWrapper) {
	return handle(wrapper, "editor.table.row-handle")
}

function columnHandle(wrapper: VueWrapper) {
	return handle(wrapper, "editor.table.column-handle")
}

function highlight(wrapper: VueWrapper) {
	return wrapper.get(HIGHLIGHT)
}

// openMenu hovers a cell of the row or column and clicks its handle,
// which the menu trigger opens on
async function openMenu(
	wrapper: VueWrapper,
	axis: "row" | "column",
	index: number,
) {
	await hover(wrapper, axis === "row" ? index : 1, axis === "row" ? 0 : index)
	const target = axis === "row" ? rowHandle(wrapper) : columnHandle(wrapper)
	await target?.trigger("click")
	await nextTick()
	await nextTick()
}

function press(target: ReturnType<typeof handle>, x: number, y: number) {
	target?.element.dispatchEvent(pointer("pointerdown", x, y))
}

function pointer(type: string, clientX: number, clientY: number): PointerEvent {
	return new PointerEvent(type, {
		bubbles: true,
		cancelable: true,
		button: 0,
		clientX: clientX,
		clientY: clientY,
	})
}

// the ghost is teleported into <body>
function ghostElem(): DOMWrapper<Element> {
	const ghost = document.body.querySelector(GHOST)
	if (!ghost) {
		throw new Error("no ghost is shown")
	}

	return new DOMWrapper(ghost)
}

function aligns(doc: PMNode): unknown[][] {
	const rows: unknown[][] = []
	doc.child(0).forEach((row) => {
		const cells: unknown[] = []
		row.forEach((cell) => cells.push(cell.attrs.align))
		rows.push(cells)
	})

	return rows
}

function texts(doc: PMNode): string[][] {
	const rows: string[][] = []
	doc.child(0).forEach((row) => {
		const cells: string[] = []
		row.forEach((cell) => cells.push(cell.textContent))
		rows.push(cells)
	})

	return rows
}
