import { mountSuspended } from "@nuxt/test-utils/runtime"
import { enableAutoUnmount, flushPromises } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	stubXMLHttpRequest,
	type FakeXMLHttpRequest,
} from "~/composables/api/test-helpers"
import DocumentImportModal from "./DocumentImportModal.vue"
import {
	clearTeleportedOverlays,
	raisedToasts,
	t,
	teleportedButton,
} from "./test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const DOC_ID = "d1aaaaaaaaaaaaaaaaaa"

enableAutoUnmount(afterEach)

// the dialog teleports into <body>, and the XMLHttpRequest stub, the
// mocked toast and the query cache are shared by every mount
describe("<DocumentImportModal>", { concurrent: false }, () => {
	let requests: FakeXMLHttpRequest[]

	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		vi.mocked(toast.custom).mockClear()
		requests = stubXMLHttpRequest()
	})

	afterEach(() => {
		vi.useRealTimers()
	})

	it("offers both pickers and keeps Import disabled until something is chosen", async ({
		expect,
	}) => {
		await mountModal()

		expect.soft(dialogText()).toContain(t("import.zone.prompt"))
		expect.soft(teleportedButton(t("import.zone.choose-files"))).toBeTruthy()
		expect.soft(teleportedButton(t("import.zone.choose-folder"))).toBeTruthy()
		expect.soft(importButton().disabled).toBe(true)
	})

	it("shows a chosen folder with what it holds and its size", async ({
		expect,
	}) => {
		await mountModal()

		await chooseFolder([
			folderFile("handbook/README.md", 400_000),
			folderFile("handbook/a.md", 400_000),
			folderFile("handbook/logo.png", 450_000),
		])

		expect.soft(dialogText()).toContain("handbook")
		expect
			.soft(dialogText())
			.not.toContain(t("import.name-and-more", { name: "handbook", count: 2 }))
		expect.soft(dialogText()).toContain(t("import.kind.folder"))
		expect
			.soft(dialogText())
			.toContain(
				`${t("import.found.pages", { count: 2 }, 2)} · ${t("import.found.images", { count: 1 }, 1)}`,
			)
		expect.soft(dialogText()).toContain("1.3 MB")
		expect.soft(importButton().disabled).toBe(false)
	})

	it("names loose files by the first one and how many follow it", async ({
		expect,
	}) => {
		await mountModal()

		await chooseFiles([
			new File(["a"], "a.md"),
			new File(["b"], "b.pdf"),
			new File(["c"], "c.md"),
		])

		expect
			.soft(dialogText())
			.toContain(t("import.name-and-more", { name: "a.md", count: 2 }))
		expect.soft(dialogText()).toContain(t("import.kind.files", {}, 3))
		expect
			.soft(dialogText())
			.toContain(t("import.found.others", { count: 1 }, 1))
	})

	it.for([
		{
			name: "files without Markdown",
			input: () => [new File(["x"], "logo.png")],
			expected: () => t("import.errors.no-markdown"),
		},
		{
			name: "a zip over the size limit",
			input: () => [sizedFile("export.zip", 100_000_001)],
			expected: () => t("import.errors.too-large", { limit: "100 MB" }),
		},
	])(
		"refuses $name before uploading",
		async ({ input, expected }, { expect }) => {
			await mountModal()

			await chooseFiles(input())

			expect.soft(dialogText()).toContain(expected())
			expect.soft(importButton().disabled).toBe(true)
		},
	)

	it("returns to the empty zone when the choice is cleared", async ({
		expect,
	}) => {
		await mountModal()
		await chooseFiles([new File(["a"], "a.md")])

		teleportedButton(t("import.zone.clear")).click()
		await nextTick()

		expect.soft(dialogText()).toContain(t("import.zone.prompt"))
		expect.soft(importButton().disabled).toBe(true)
	})

	it("shows the drop target while files are dragged over the dialog", async ({
		expect,
	}) => {
		await mountModal()

		dropTarget().dispatchEvent(dragEvent("dragenter"))
		await nextTick()

		expect(dialogText()).toContain(t("import.zone.dragging"))
	})

	it("keeps a file dropped beside the dialog from opening in the tab", async ({
		expect,
	}) => {
		await mountModal()
		const event = dragEvent("drop", { types: ["Files"], dropEffect: "copy" })

		document.body.dispatchEvent(event)

		expect.soft(event.defaultPrevented).toBe(true)
		expect
			.soft(
				(event as Event & { dataTransfer: DataTransfer }).dataTransfer
					.dropEffect,
			)
			.toBe("none")
		expect.soft(dialogText()).toContain(t("import.zone.prompt"))
	})

	it("drops a folder read that ends after the dialog opened again", async ({
		expect,
	}) => {
		const wrapper = await mountModal()
		const drop = slowDrop("late.md")
		dropTarget().dispatchEvent(dragEvent("drop", drop.transfer))
		await wrapper.setProps({ modelValue: false })
		await wrapper.setProps({ modelValue: true })

		drop.finish()
		await flushPromises()

		expect.soft(dialogText()).toContain(t("import.zone.prompt"))
		expect.soft(dialogText()).not.toContain("late.md")
	})

	it("keeps a file picked while an earlier drop was still being read", async ({
		expect,
	}) => {
		await mountModal()
		const drop = slowDrop("late.md")
		dropTarget().dispatchEvent(dragEvent("drop", drop.transfer))
		await chooseFiles([new File(["b"], "picked.md")])

		drop.finish()
		await flushPromises()

		expect.soft(dialogText()).toContain("picked.md")
		expect.soft(dialogText()).not.toContain("late.md")
	})

	it("holds Import while a dropped folder is still being read", async ({
		expect,
	}) => {
		await mountModal()
		await chooseFiles([new File(["a"], "a.md")])

		dropTarget().dispatchEvent(dragEvent("drop", slowDrop("late.md").transfer))
		await nextTick()

		expect.soft(importButton().disabled).toBe(true)
		expect.soft(requests).toHaveLength(0)
	})

	it("takes a dropped zip as the choice", async ({ expect }) => {
		await mountModal()
		const transfer = {
			types: ["Files"],
			items: [],
			files: [new File(["zip"], "export.zip")],
		}

		dropTarget().dispatchEvent(dragEvent("dragenter", transfer))
		dropTarget().dispatchEvent(dragEvent("drop", transfer))
		await flushPromises()

		expect.soft(dialogText()).toContain("export.zip")
		expect.soft(dialogText()).toContain(t("import.kind.zip"))
		expect.soft(dialogText()).toContain(t("import.found.zip"))
		expect.soft(dialogText()).not.toContain(t("import.zone.dragging"))
	})

	describe("while importing", { concurrent: false }, () => {
		it("shows the real upload progress and locks the choice", async ({
			expect,
		}) => {
			await mountModal()
			await chooseFiles([sizedFile("a.md", 12_400_000)])
			await startImport()

			requests[0]?.progress(63, 100)
			await nextTick()

			expect.soft(dialogText()).toContain(t("import.status.uploading"))
			expect
				.soft(dialogText())
				.toContain(
					t("import.status.uploaded", { loaded: "7.8", total: "12.4 MB" }),
				)
			expect
				.soft(importButton(t("import.importing-button")).disabled)
				.toBe(true)
			expect.soft(clearButton()).toBeUndefined()
		})

		it("says it creates the pages once the upload ends", async ({ expect }) => {
			await mountModal()
			await chooseFiles([new File(["a"], "a.md")])
			vi.useFakeTimers()
			await startImport()

			requests[0]?.finishUpload()
			await vi.advanceTimersByTimeAsync(1000)

			expect(dialogText()).toContain(t("import.status.creating"))
		})

		it("keeps showing the upload for 1s when it ends sooner", async ({
			expect,
		}) => {
			await mountModal()
			await chooseFiles([new File(["a"], "a.md")])
			vi.useFakeTimers()
			await startImport()

			requests[0]?.finishUpload()
			await vi.advanceTimersByTimeAsync(999)

			expect.soft(dialogText()).toContain(t("import.status.uploading"))
			expect.soft(dialogText()).not.toContain(t("import.status.creating"))
		})

		it("cancels the request and keeps the choice when Cancel is pressed", async ({
			expect,
		}) => {
			const wrapper = await mountModal()
			await chooseFiles([new File(["a"], "a.md")])
			await startImport()

			teleportedButton(t("import.cancel-button")).click()
			await flushPromises()

			expect.soft(requests[0]?.abortCalls).toBe(1)
			expect.soft(wrapper.emitted("update:modelValue")).toBeUndefined()
			expect.soft(importButton().disabled).toBe(false)
			expect.soft(dialogText()).toContain("a.md")
			expect.soft(dialogText()).not.toContain(t("import.errors.failed"))
		})

		it("cancels the request when the dialog's close button is pressed", async ({
			expect,
		}) => {
			const wrapper = await mountModal()
			await chooseFiles([new File(["a"], "a.md")])
			await startImport()

			teleportedButton(t("general.modal-close-screen-reader-hint")).click()
			await flushPromises()

			expect.soft(requests[0]?.abortCalls).toBe(1)
			expect.soft(wrapper.emitted("update:modelValue")).toBeUndefined()
		})
	})

	it("shows the page creation for 600ms when the server answers sooner", async ({
		expect,
	}) => {
		const wrapper = await mountModal()
		await chooseFiles([new File(["a"], "a.md")])
		vi.useFakeTimers()
		await startImport()

		requests[0]?.finishUpload()
		requests[0]?.respond(201, {
			documentId: DOC_ID,
			pages: 1,
			losses: [],
			skipped: [],
		})
		await vi.advanceTimersByTimeAsync(1599)

		expect.soft(wrapper.emitted("update:modelValue")).toBeUndefined()
		expect.soft(dialogText()).toContain(t("import.status.creating"))
		expect.soft(raisedToasts()).toEqual([])
	})

	it("closes without opening the page when closed after the server answered", async ({
		expect,
	}) => {
		const wrapper = await mountModal()
		await chooseFiles([new File(["a"], "a.md")])
		vi.useFakeTimers()
		await startImport()
		requests[0]?.finishUpload()
		requests[0]?.respond(201, {
			documentId: DOC_ID,
			pages: 2,
			losses: [],
			skipped: [],
		})
		await vi.advanceTimersByTimeAsync(0)

		teleportedButton(t("import.cancel-button")).click()
		await vi.advanceTimersByTimeAsync(0)

		expect.soft(requests[0]?.abortCalls).toBe(0)
		expect.soft(wrapper.emitted("update:modelValue")).toEqual([[false]])
		expect.soft(wrapper.emitted("open-document")).toBeUndefined()
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("import.success", { count: 2 }, 2),
			}),
		])
	})

	it("closes, raises the success toast and opens the page when nothing is reported", async ({
		expect,
	}) => {
		const wrapper = await mountModal()
		await chooseFiles([new File(["a"], "a.md")])
		vi.useFakeTimers()
		await startImport()

		requests[0]?.respond(201, {
			documentId: DOC_ID,
			pages: 2,
			losses: [],
			skipped: [],
		})
		await vi.advanceTimersByTimeAsync(1600)

		expect.soft(wrapper.emitted("update:modelValue")).toEqual([[false]])
		expect.soft(wrapper.emitted("open-document")).toEqual([[DOC_ID]])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("import.success", { count: 2 }, 2),
			}),
		])
	})

	it("lists what was changed or left out, then opens the page on request", async ({
		expect,
	}) => {
		const wrapper = await mountModal()
		await chooseFiles([new File(["a"], "a.md")])
		vi.useFakeTimers()
		await startImport()
		requests[0]?.respond(201, {
			documentId: DOC_ID,
			pages: 3,
			losses: [
				{
					kind: "component",
					count: 2,
					places: [{ path: "api/ref.mdx", line: 7 }],
				},
			],
			skipped: [{ path: "intro.mov", reason: "unreferenced" }],
		})
		await vi.advanceTimersByTimeAsync(1600)

		expect
			.soft(dialogText())
			.toContain(t("import.report.title", { count: 3 }, 3))
		expect
			.soft(dialogText())
			.toContain(t("import.report.description", { count: 3 }, 3))
		expect.soft(dialogText()).toContain("api/ref.mdx:7")
		expect.soft(dialogText()).toContain(t("import.loss.component"))
		expect.soft(dialogText()).toContain(t("import.report.more", { count: 1 }))
		expect.soft(dialogText()).toContain("intro.mov")
		expect.soft(dialogText()).toContain(t("import.skipped.unreferenced"))
		expect.soft(raisedToasts()).toEqual([])
		expect.soft(wrapper.emitted("open-document")).toBeUndefined()

		teleportedButton(t("import.report.open-button")).click()
		await nextTick()

		expect.soft(wrapper.emitted("update:modelValue")).toEqual([[false]])
		expect.soft(wrapper.emitted("open-document")).toEqual([[DOC_ID]])
	})

	it.for([
		{
			name: "no Markdown",
			status: 400,
			code: "import.no_markdown",
			key: "no-markdown",
		},
		{
			name: "a broken zip",
			status: 400,
			code: "import.invalid_zip",
			key: "invalid-zip",
		},
		{
			name: "too many files",
			status: 400,
			code: "import.too_large",
			key: "too-many-files",
		},
		{
			name: "too many pages",
			status: 400,
			code: "import.too_many_pages",
			key: "too-many-pages",
		},
		{
			name: "too much text",
			status: 400,
			code: "import.too_much_text",
			key: "too-much-text",
		},
		{
			name: "a role refusal on the parent document",
			status: 403,
			code: "document_access.insufficient_role",
			key: "role",
		},
		{
			name: "a body the front door refuses",
			status: 413,
			code: undefined,
			key: "too-many-files",
		},
		{ name: "an unknown error", status: 500, code: "internal", key: "failed" },
	])(
		"keeps the choice and offers a retry after $name",
		async ({ status, code, key }, { expect }) => {
			await mountModal()
			await chooseFiles([new File(["a"], "a.md")])
			await startImport()

			requests[0]?.respond(status, { code: code })
			await flushPromises()

			expect.soft(dialogText()).toContain(t(`import.errors.${key}`))
			expect.soft(dialogText()).toContain("a.md")
			expect.soft(importButton(t("import.retry-button")).disabled).toBe(false)
		},
	)

	it("says when the server cannot be reached", async ({ expect }) => {
		await mountModal()
		await chooseFiles([new File(["a"], "a.md")])
		await startImport()

		requests[0]?.failToConnect()
		await flushPromises()

		expect(dialogText()).toContain(t("import.errors.unreachable"))
	})

	it("closes when Cancel is pressed with nothing running", async ({
		expect,
	}) => {
		const wrapper = await mountModal()

		teleportedButton(t("import.cancel-button")).click()
		await nextTick()

		expect(wrapper.emitted("update:modelValue")).toEqual([[false]])
	})

	it("starts empty when it opens again", async ({ expect }) => {
		const wrapper = await mountModal()
		await chooseFiles([new File(["a"], "a.md")])

		await wrapper.setProps({ modelValue: false })
		await wrapper.setProps({ modelValue: true })

		expect(dialogText()).toContain(t("import.zone.prompt"))
	})
})

function mountModal() {
	return mountSuspended(DocumentImportModal, {
		props: { modelValue: true },
	})
}

function dialogText() {
	return (
		document.body.querySelector("[data-slot='dialog-content']")?.textContent ??
		""
	)
}

function dropTarget(): HTMLElement {
	const elem = document.body.querySelector<HTMLElement>(
		"[data-slot='dialog-content'] > div",
	)
	if (!elem) {
		throw new Error("no drop target")
	}

	return elem
}

function importButton(label = t("import.import-button")) {
	return teleportedButton(label)
}

function clearButton() {
	return Array.from(document.body.querySelectorAll("button")).find((el) =>
		el.textContent.includes(t("import.zone.clear")),
	)
}

async function chooseFiles(files: File[]) {
	await pick("input[type='file']:not([webkitdirectory])", files)
}

async function chooseFolder(files: File[]) {
	await pick("input[webkitdirectory]", files)
}

// a file input's files cannot be set from script, so the picked list is
// put on the element before its change event
async function pick(selector: string, files: File[]) {
	const input = document.body.querySelector<HTMLInputElement>(selector)
	if (!input) {
		throw new Error(`no input matching ${selector}`)
	}

	Object.defineProperty(input, "files", { value: files, configurable: true })
	input.dispatchEvent(new Event("change"))
	await nextTick()
}

async function startImport() {
	importButton().click()
	await flushPromises()
}

function folderFile(path: string, size: number): File {
	const file = sizedFile(path.split("/").at(-1) ?? path, size)
	Object.defineProperty(file, "webkitRelativePath", { value: path })

	return file
}

// a file that reports size bytes without holding them
function sizedFile(name: string, size: number): File {
	const file = new File(["x"], name)
	Object.defineProperty(file, "size", { value: size })

	return file
}

function dragEvent(
	type: string,
	transfer: object = { types: ["Files"] },
): Event {
	return Object.assign(new Event(type, { bubbles: true, cancelable: true }), {
		dataTransfer: transfer,
	})
}

// a dropped file whose read ends only when finish is called
function slowDrop(name: string) {
	let giveFile: (file: File) => void = () => undefined
	const entry = {
		isFile: true,
		isDirectory: false,
		fullPath: `/${name}`,
		file: (resolve: (file: File) => void) => {
			giveFile = resolve
		},
	}

	return {
		transfer: {
			types: ["Files"],
			items: [{ kind: "file", webkitGetAsEntry: () => entry }],
			files: [],
		},
		finish: () => {
			giveFile(new File(["x"], name))
		},
	}
}
