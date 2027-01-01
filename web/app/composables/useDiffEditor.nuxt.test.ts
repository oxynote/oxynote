import { describe, it, vi } from "vitest"
import { nextTick, shallowRef } from "vue"
import * as Y from "yjs"
import { useDiffEditor } from "./useDiffEditor"
import {
	CONTENT_STUB_EXTENSIONS,
	makeYdoc,
	paragraphElem,
} from "~/components/editor/test-helpers"

// the debounced recompute holds fake timers, so the tests cannot
// interleave — each test destroys the editor it creates
describe("useDiffEditor", { concurrent: false }, () => {
	it("starts with the merged content of both documents", ({ expect }) => {
		const diff = useDiffEditor(
			() => makeYdoc("hello"),
			() => makeYdoc("hello", "world"),
			CONTENT_STUB_EXTENSIONS,
		)

		expect(diff.editor.value?.getText()).toContain("hello")
		expect(diff.editor.value?.getText()).toContain("world")
		expect(diff.positionMap.value).toHaveLength(2)

		diff.destroy()

		expect(diff.editor.value).toBeNull()
	})

	it("stays empty when both documents are empty", ({ expect }) => {
		const diff = useDiffEditor(
			() => new Y.Doc(),
			() => new Y.Doc(),
			CONTENT_STUB_EXTENSIONS,
		)

		expect(diff.editor.value?.getText()).toBe("")
		expect(diff.positionMap.value).toEqual([])

		diff.destroy()
	})

	it("recomputes after the debounce when a document changes", ({ expect }) => {
		vi.useFakeTimers()

		try {
			const active = makeYdoc("hello")
			const diff = useDiffEditor(
				() => makeYdoc("hello"),
				() => active,
				CONTENT_STUB_EXTENSIONS,
			)

			active.getXmlFragment("content").insert(1, [paragraphElem("world")])

			expect(diff.editor.value?.getText()).not.toContain("world")

			vi.advanceTimersByTime(250)

			expect(diff.editor.value?.getText()).toContain("world")

			diff.destroy()
		} finally {
			vi.useRealTimers()
		}
	})

	it("recomputes for every change but the one written without a recompute", ({
		expect,
	}) => {
		vi.useFakeTimers()

		try {
			const active = makeYdoc("hello")
			const diff = useDiffEditor(
				() => makeYdoc("hello"),
				() => active,
				CONTENT_STUB_EXTENSIONS,
			)
			const content = active.getXmlFragment("content")

			diff.writeWithoutRecompute(() => {
				content.insert(1, [paragraphElem("world")])
			})
			vi.advanceTimersByTime(2000)

			expect(diff.editor.value?.getText()).not.toContain("world")

			diff.writeWithoutRecompute(() => {
				content.insert(2, [paragraphElem("more")])
			})
			content.insert(3, [paragraphElem("edit")])
			vi.advanceTimersByTime(250)

			expect(diff.editor.value?.getText()).toContain("edit")

			diff.destroy()
		} finally {
			vi.useRealTimers()
		}
	})

	it("recomputes again after a write that failed", ({ expect }) => {
		vi.useFakeTimers()

		try {
			const active = makeYdoc("hello")
			const diff = useDiffEditor(
				() => makeYdoc("hello"),
				() => active,
				CONTENT_STUB_EXTENSIONS,
			)

			expect(() => {
				diff.writeWithoutRecompute(() => {
					throw new Error("the write failed")
				})
			}).toThrow("the write failed")
			active.getXmlFragment("content").insert(1, [paragraphElem("world")])
			vi.advanceTimersByTime(250)

			expect(diff.editor.value?.getText()).toContain("world")

			diff.destroy()
		} finally {
			vi.useRealTimers()
		}
	})

	it("recomputes immediately when a document reference is swapped", async ({
		expect,
	}) => {
		const target = shallowRef(makeYdoc("one"))
		const diff = useDiffEditor(
			() => target.value,
			() => makeYdoc("one"),
			CONTENT_STUB_EXTENSIONS,
		)

		target.value = makeYdoc("two")
		await nextTick()

		expect(diff.editor.value?.getText()).toContain("two")

		diff.destroy()
	})

	it("stops reacting after destroy", ({ expect }) => {
		vi.useFakeTimers()

		try {
			const active = makeYdoc("hello")
			const diff = useDiffEditor(
				() => makeYdoc("hello"),
				() => active,
				CONTENT_STUB_EXTENSIONS,
			)

			diff.destroy()

			expect(() => {
				active.getXmlFragment("content").insert(1, [paragraphElem("world")])
				vi.advanceTimersByTime(250)
			}).not.toThrow()
			expect(diff.editor.value).toBeNull()
		} finally {
			vi.useRealTimers()
		}
	})
})
