import { describe, it, vi } from "vitest"
import { useDiffEditor } from "./useDiffEditor"
import {
	CONTENT_STUB_EXTENSIONS,
	makeYdoc,
} from "~/components/editor/test-helpers"

vi.mock("~/components/editor/schema-extensions", () => ({
	editorProseClass: "",
}))

const TEXTS = Array.from({ length: 80 }, (_, i) => `paragraph ${i + 1}`)

describe("useDiffEditor", { concurrent: false }, () => {
	it("keeps the page still when the editor is first focused", async ({
		expect,
	}) => {
		const diff = useDiffEditor(
			() => makeYdoc(...TEXTS),
			() => makeYdoc(...TEXTS),
			CONTENT_STUB_EXTENSIONS,
		)
		const view = diff.editor.value?.view
		if (!view) {
			throw new Error("the diff editor was not created")
		}

		try {
			document.body.append(view.dom)
			window.scrollTo(0, 0)

			expect(view.state.selection.from).toBe(view.state.doc.content.size - 1)
			expect(document.scrollingElement?.scrollHeight).toBeGreaterThan(
				window.innerHeight,
			)

			// a press on a block that ProseMirror ignores focuses the editor
			// without scrolling. Chrome then puts its cursor at the start. A
			// moment later ProseMirror puts its own cursor back at the end and
			// scrolls to it, unless the diff editor stops that scroll.
			const cursorRestored = new Promise<void>((resolve) => {
				const onSelectionChange = () => {
					const anchor = getSelection()?.anchorNode ?? null
					if (view.dom.lastElementChild?.contains(anchor)) {
						document.removeEventListener("selectionchange", onSelectionChange)
						resolve()
					}
				}

				document.addEventListener("selectionchange", onSelectionChange)
			})
			const handleScrollToSelection = vi.fn(view.props.handleScrollToSelection)
			view.setProps({ handleScrollToSelection })
			view.dom.focus({ preventScroll: true })
			await cursorRestored

			expect.soft(handleScrollToSelection).toHaveBeenCalledOnce()
			expect.soft(window.scrollY).toBe(0)
		} finally {
			diff.destroy()
			view.dom.remove()
		}
	})
})
