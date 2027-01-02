import { mockNuxtImport, registerEndpoint } from "@nuxt/test-utils/runtime"
import type { Editor } from "@tiptap/core"
import type { HocuspocusProvider } from "@hocuspocus/provider"
import {
	type DOMWrapper,
	enableAutoUnmount,
	flushPromises,
	type VueWrapper,
} from "@vue/test-utils"
import { setResponseStatus, type H3Event } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import { Awareness } from "y-protocols/awareness"
import * as Y from "yjs"
import NameEditor from "./NameEditor.vue"
import IconPicker from "./IconPicker.vue"
import DiffTitle from "./diff/DiffTitle.vue"
import HookDiffMarker from "./hooks/HookDiffMarker.vue"
import { HOOK_BAR_STATUS_CLASS } from "./hooks/hook-status"
import ReviewerList from "./ReviewerList.vue"
import {
	clearQueryCache,
	disposeMockEndpoints,
	makeXid,
	mockEndpoint,
	seedQueryData,
	trackEndpointDisposal,
} from "~/composables/api/test-helpers"
import {
	clearTeleportedOverlays,
	emitFrom,
	findButtonByText,
	menuItem,
	mountUnderTooltipProvider,
	raisedToasts,
	refuseForRole,
	renderedIconNames,
	seedAuthOrganization,
	seedAuthSession,
	seedDocumentRole,
	settleMutations,
	t,
	WAIT_FOR_OPTIONS,
} from "~/components/test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const reloadPage = vi.hoisted(() => vi.fn())

mockNuxtImport("reloadNuxtApp", () => reloadPage)

const DOCUMENT_ID = makeXid("doc")
const BRANCH_ID = makeXid("brancha")
const TARGET_BRANCH_ID = makeXid("branchb")
const ME = makeXid("usme")

const REVIEWABLE_ACTION_DELAY_MS = 300
// the stored status of a website hook whose last check failed
const FAILED_STATUS: DocumentHookStatus = "unreachable_url"

interface Branch {
	ydoc: Y.Doc
	provider: HocuspocusProvider
}

function makeBranch(icon = "mingcute:tag-fill"): Branch {
	const ydoc = new Y.Doc()
	ydoc.getText("icon").insert(0, icon)

	return {
		ydoc: ydoc,
		provider: {
			document: ydoc,
			awareness: new Awareness(ydoc),
		} as unknown as HocuspocusProvider,
	}
}

function titleOf(ydoc: Y.Doc, text: string) {
	const paragraph = new Y.XmlElement("paragraph")
	paragraph.insert(0, [new Y.XmlText(text)])
	ydoc.getXmlFragment("name").insert(0, [paragraph])
}

// the merge request goes through the auth-realtime client, which asks for
// an absolute url; the path spelling is the one the test-time app answers
function mockMergeEndpoint(respond: (event: H3Event) => unknown) {
	const calls: unknown[] = []
	const handler = (event: H3Event) => {
		calls.push(true)

		return respond(event)
	}

	trackEndpointDisposal(
		registerEndpoint(
			`http://test.local/auth-realtime/api/documents/${DOCUMENT_ID}/merge`,
			{ method: "PUT", handler: handler },
		),
	)
	trackEndpointDisposal(
		registerEndpoint(`/auth-realtime/api/documents/${DOCUMENT_ID}/merge`, {
			method: "PUT",
			handler: handler,
		}),
	)

	return calls
}

function mountEditor(
	options: {
		active?: Branch
		target?: Branch | null
		activeBranchHooks?: DocumentHook[]
		targetBranchHooks?: DocumentHook[]
		contentEditor?: unknown
	} = {},
) {
	const active = options.active ?? makeBranch()

	// the hook icon stack carries tooltips, whose context the app installs
	// once at page level
	return mountUnderTooltipProvider(NameEditor, {
		props: {
			activeBranchHooks: options.activeBranchHooks ?? [],
			targetBranchHooks: options.targetBranchHooks ?? [],
			activeBranchYdoc: active.ydoc,
			activeBranchProvider: active.provider,
			targetBranchProvider: options.target?.provider ?? null,
			contentEditor: options.contentEditor ?? null,
			userCaretDetails: { name: "Me", color: "#ff0000" },
			timestamps: {},
		},
	})
}

async function openActionMenu(wrapper: VueWrapper) {
	const trigger = actionMenuTrigger(wrapper)
	await trigger?.trigger("pointerdown", { button: 0 })
	await trigger?.trigger("click")
	await nextTick()
}

// the hook handle and the icon picker come first, then the review action
// and the menu that switches between the review actions
function actionMenuTrigger(wrapper: VueWrapper) {
	return wrapper.findAll("button")[3]
}

function hookHandle(wrapper: VueWrapper) {
	return wrapper.get(".group\\/hook-handle")
}

function touchInit(pointerId: number) {
	return { pointerType: "touch", pointerId, isPrimary: true, button: 0 }
}

// the finger lifts or the browser takes the touch over. The mount is not
// attached to the page, so the event goes to the document directly.
async function liftFinger(type: string, pointerId = 1) {
	document.dispatchEvent(
		new PointerEvent(type, { ...touchInit(pointerId), cancelable: true }),
	)
	await nextTick()
}

// a finger resting on the target for as long as a hold takes
async function holdTitle(
	target: Pick<DOMWrapper<Element>, "trigger">,
	pointerId = 1,
) {
	await target.trigger("pointerdown", touchInit(pointerId))
	await vi.advanceTimersByTimeAsync(300)
	await nextTick()
}

// the panel marking the title is appended to the body, the way the drag
// handle marks the block it points at
function highlightPanels(): NodeListOf<Element> {
	return document.body.querySelectorAll("[aria-hidden='true'].z-editor-overlay")
}

// the wrapper is the tooltip provider the editor is mounted inside, so
// the editor's own events are read off the component
function emittedFrom(wrapper: VueWrapper, event: string): unknown[][] {
	return wrapper.findComponent(NameEditor).emitted(event) ?? []
}

// the editor store, the auth and query caches, the mocked toast module
// and the teleported overlays are all shared, so these tests cannot
// interleave
describe("<NameEditor>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		useEditorMeta().setEditable(true)
		useEditorStore().updateActiveDocumentId(DOCUMENT_ID)
		seedDocumentRole(DOCUMENT_ID, "admin")
		useEditorStore().updateActiveBranchId(BRANCH_ID)
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		useEditorStore().setBranchReviewableActionsActive(false)
		useEditorStore().setReviewableDiffActive(false)
		useEditorStore().setActivityTimelineActive(false)
		seedAuthSession({ id: ME, name: "Me" })
		seedAuthOrganization({ members: [] })
		seedQueryData(["documents", DOCUMENT_ID, "branches"], [{ id: BRANCH_ID }])
		seedQueryData(
			["documents", DOCUMENT_ID, "branches", BRANCH_ID, "reviewers"],
			[],
		)
	})

	afterEach(() => {
		vi.useRealTimers()
		disposeMockEndpoints()
	})

	it("highlights the page while the title is held, before any menu opens", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		vi.useFakeTimers()
		await holdTitle(wrapper.get(".group\\/name-editor"))

		expect.soft(highlightPanels()).toHaveLength(1)
		expect.soft(hookHandle(wrapper).attributes("aria-expanded")).toBe("false")
	})

	it("opens the page hook menu when the held finger lifts", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		vi.useFakeTimers()
		await holdTitle(wrapper.get(".group\\/name-editor"))
		await liftFinger("pointerup")

		expect.soft(hookHandle(wrapper).attributes("aria-expanded")).toBe("true")
		expect.soft(document.body.querySelector("[role='menu']")).not.toBeNull()
		expect
			.soft(
				document.body
					.querySelector("[data-slot='dropdown-menu-content']")
					?.classList.contains("select-none"),
			)
			.toBe(true)
		expect.soft(highlightPanels()).toHaveLength(1)
	})

	it("drops the highlight without a menu when the title hold is cancelled", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		vi.useFakeTimers()
		await holdTitle(wrapper.get(".group\\/name-editor"))
		await liftFinger("pointercancel")

		expect.soft(highlightPanels()).toHaveLength(0)
		expect.soft(hookHandle(wrapper).attributes("aria-expanded")).toBe("false")
	})

	it.for(["pointerup", "pointercancel"])(
		"keeps the page hook menu closed when %s interrupts the touch hold",
		async (event, { expect }) => {
			const wrapper = await mountEditor()
			vi.useFakeTimers()
			await wrapper
				.get(".group\\/name-editor")
				.trigger("pointerdown", touchInit(1))
			await vi.advanceTimersByTimeAsync(200)

			await liftFinger(event)
			await vi.advanceTimersByTimeAsync(300)

			expect.soft(hookHandle(wrapper).attributes("aria-expanded")).toBe("false")
			expect.soft(highlightPanels()).toHaveLength(0)
		},
	)

	it("opens the page hook menu from a hold on the title icon", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		vi.useFakeTimers()
		await holdTitle(wrapper.findComponent(IconPicker).get("button"))
		await liftFinger("pointerup")

		expect(hookHandle(wrapper).attributes("aria-expanded")).toBe("true")
	})

	it("leaves a hold beside the title alone", async ({ expect }) => {
		const wrapper = await mountEditor()
		vi.useFakeTimers()
		await holdTitle(wrapper.get(".group\\/name-line"))

		expect.soft(highlightPanels()).toHaveLength(0)
		expect.soft(hookHandle(wrapper).attributes("aria-expanded")).toBe("false")
	})

	it("hides the hook handle on a screen without hover", async ({ expect }) => {
		const wrapper = await mountEditor()

		expect(hookHandle(wrapper).classes()).toEqual(
			expect.arrayContaining([
				"[@media(hover:none)]:opacity-0!",
				"[@media(hover:none)]:pointer-events-none!",
			]),
		)
	})

	it("reopens the page hook menu after a touch-opened menu is dismissed", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		vi.useFakeTimers()
		const title = wrapper.get(".group\\/name-editor")
		await holdTitle(title)
		await liftFinger("pointerup")
		document.body
			.querySelector("[role='menu']")
			?.dispatchEvent(
				new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
			)
		await vi.advanceTimersByTimeAsync(200)
		expect(hookHandle(wrapper).attributes("aria-expanded")).toBe("false")
		await holdTitle(title, 2)

		await liftFinger("pointerup", 2)

		expect.soft(hookHandle(wrapper).attributes("aria-expanded")).toBe("true")
		expect.soft(document.body.querySelectorAll("[role='menu']")).toHaveLength(1)
	})

	it("shows the icon the branch carries", async ({ expect }) => {
		const wrapper = await mountEditor({
			active: makeBranch("mingcute:at-fill"),
		})

		expect(wrapper.findComponent(IconPicker).props("icon")).toBe(
			"mingcute:at-fill",
		)
	})

	it("stores a newly picked icon on the branch", async ({ expect }) => {
		const active = makeBranch()
		const wrapper = await mountEditor({ active: active })

		emitFrom(wrapper, IconPicker, "select", "mingcute:hashtag-fill")
		await nextTick()

		expect(active.ydoc.getText("icon").toJSON()).toBe("mingcute:hashtag-fill")
		expect(emittedFrom(wrapper, "updated-live-icon").at(-1)).toEqual([
			"mingcute:hashtag-fill",
		])
	})

	it("follows an icon change made by a collaborator", async ({ expect }) => {
		const active = makeBranch()
		const wrapper = await mountEditor({ active: active })

		active.ydoc.getText("icon").delete(0, active.ydoc.getText("icon").length)
		active.ydoc.getText("icon").insert(0, "mingcute:at-fill")
		await nextTick()

		expect(wrapper.findComponent(IconPicker).props("icon")).toBe(
			"mingcute:at-fill",
		)
	})

	it("marks the icon as changed only while a diff is shown", async ({
		expect,
	}) => {
		const wrapper = await mountEditor({
			active: makeBranch("mingcute:at-fill"),
			target: makeBranch("mingcute:tag-fill"),
		})

		expect(wrapper.findComponent(IconPicker).props("isModified")).toBe(false)

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.findComponent(IconPicker).props("isModified")).toBe(true)
	})

	it("hands the name editor to the host once it is ready", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()

		await vi.waitFor(() => {
			expect(emittedFrom(wrapper, "editor-ready")).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("offers a reload after a content error disables editing and collaboration", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		await vi.waitFor(() => {
			expect(emittedFrom(wrapper, "editor-ready")).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		const editor = emittedFrom(wrapper, "editor-ready")[0]?.[0] as Editor
		const disableCollaboration = vi.fn()
		reloadPage.mockReset()
		editor.emit("contentError", {
			editor,
			error: new Error("invalid content"),
			disableCollaboration,
		})

		expect(editor.isEditable).toBe(false)
		expect(disableCollaboration).toHaveBeenCalledExactlyOnceWith()
		expect(toast.custom).toHaveBeenCalledTimes(1)
		const render = vi.mocked(toast.custom).mock.calls[0]?.[0] as () => VNode
		const action = render().props?.action as {
			label: string
			onClick: () => void
		}
		expect(action.label).toBe(t("editor.reload-page"))
		expect(reloadPage).not.toHaveBeenCalled()
		action.onClick()
		expect(reloadPage).toHaveBeenCalledExactlyOnceWith({ force: true })
	})

	it("shows the name the branch carries", async ({ expect }) => {
		const active = makeBranch()
		titleOf(active.ydoc, "Payments runbook")

		const wrapper = await mountEditor({ active: active })

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain("Payments runbook")
		}, WAIT_FOR_OPTIONS)
	})

	it("reports the name as it is edited", async ({ expect }) => {
		const active = makeBranch()
		const wrapper = await mountEditor({ active: active })
		await vi.waitFor(() => {
			expect(emittedFrom(wrapper, "editor-ready")).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)

		titleOf(active.ydoc, "Renamed")

		await vi.waitFor(() => {
			expect(emittedFrom(wrapper, "updated-live-name").at(-1)).toEqual([
				"Renamed",
			])
		}, WAIT_FOR_OPTIONS)
	})

	it.for([
		{ key: "Enter", timelineOpen: false, prevented: true, focuses: 1 },
		{ key: "Tab", timelineOpen: false, prevented: true, focuses: 1 },
		{ key: "Enter", timelineOpen: true, prevented: true, focuses: 0 },
		{ key: "Tab", timelineOpen: true, prevented: false, focuses: 0 },
	])(
		"handles $key in the title with the activity timeline open: $timelineOpen",
		async ({ key, timelineOpen, prevented, focuses }, { expect }) => {
			useEditorStore().setActivityTimelineActive(timelineOpen)
			const run = vi.fn()
			const wrapper = await mountEditor({
				contentEditor: { chain: () => ({ focus: () => ({ run }) }) },
			})
			await vi.waitFor(() => {
				expect(emittedFrom(wrapper, "editor-ready")).toHaveLength(1)
			}, WAIT_FOR_OPTIONS)
			const event = new KeyboardEvent("keydown", {
				key: key,
				bubbles: true,
				cancelable: true,
			})
			wrapper.get(".ProseMirror").element.dispatchEvent(event)

			expect(event.defaultPrevented).toBe(prevented)
			expect(run).toHaveBeenCalledTimes(focuses)
		},
	)

	it("shows the title diff instead of the editor while a diff is on", async ({
		expect,
	}) => {
		const wrapper = await mountEditor({ target: makeBranch() })

		expect(wrapper.findComponent(DiffTitle).exists()).toBe(false)

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.findComponent(DiffTitle).exists()).toBe(true)
	})

	it("keeps the plain title when there is nothing to diff against", async ({
		expect,
	}) => {
		const wrapper = await mountEditor({ target: null })
		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.findComponent(DiffTitle).exists()).toBe(false)
	})

	it("shows the page's own hooks", async ({ expect }) => {
		const wrapper = await mountEditor({
			activeBranchHooks: [
				{
					id: "hook-1",
					type: DocumentHookType.URLWatcher,
					blockId: null,
					triggered: false,
					settings: { url: "https://oxynote.test" },
					state: {},
					status: "active",
				} as unknown as DocumentHook,
				{
					id: "hook-2",
					type: DocumentHookType.URLWatcher,
					blockId: "block-1",
					triggered: false,
					settings: { url: "https://other.test" },
					state: {},
					status: "active",
				} as unknown as DocumentHook,
			],
		})

		expect(wrapper.text()).toContain(t("editor.hook-handle.screen-reader-hint"))
		expect(
			wrapper.find("[data-hook-status]").attributes("data-hook-status"),
		).toBe("fresh")
		expect(
			Object.values(HOOK_BAR_STATUS_CLASS).some((c) =>
				wrapper.find(`.${c}`).exists(),
			),
		).toBe(false)
	})

	it("reaches into both page margins for the hook handle's hover", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()

		expect(wrapper.get(".group\\/name-line").classes()).toEqual(
			expect.arrayContaining([
				"before:right-full",
				"before:w-5",
				"lg:before:w-12.5",
				"after:left-full",
				"after:w-5",
				"lg:after:w-12.5",
			]),
		)
	})

	it("tints the hook icon alone and backs the narrow dots", async ({
		expect,
	}) => {
		const wrapper = await mountEditor({
			activeBranchHooks: [pageHook("https://oxynote.test")],
		})

		expect(
			wrapper.get(".i-mingcute\\:leaf-line").attributes("data-hook-status"),
		).toBe("fresh")
		const dots = wrapper.get(".i-mingcute\\:dots-line").element
		expect(dots.closest("[data-hook-status]")).toBeNull()
		expect(dots.parentElement?.classList).toContain("bg-background-translucent")
	})

	it("leaves the hook handle untinted on a page with no hooks", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()

		expect(wrapper.find("[data-hook-status]").exists()).toBe(false)
	})

	it("marks the title when the hook handle is hovered", async ({ expect }) => {
		const wrapper = await mountEditor()
		await hookHandle(wrapper).trigger("mouseenter")

		expect(highlightPanels()).toHaveLength(1)
	})

	it("keeps the mark on while the hook menu is open", async ({ expect }) => {
		const wrapper = await mountEditor()
		const handle = hookHandle(wrapper)
		await handle.trigger("pointerdown", { button: 0 })
		await handle.trigger("click")
		await nextTick()
		await handle.trigger("mouseleave")

		expect(highlightPanels()).toHaveLength(1)
	})

	it("stretches the mark down over the content but not out to its sides", async ({
		expect,
	}) => {
		// happy-dom measures the page's own box as zero-sized, so a panel
		// that took its width from the content would come out 400px wide
		const content = document.createElement("div")
		vi.spyOn(content, "getBoundingClientRect").mockReturnValue({
			left: 0,
			top: 0,
			right: 400,
			bottom: 900,
			width: 400,
			height: 900,
			x: 0,
			y: 0,
			toJSON: () => ({}),
		})
		const wrapper = await mountEditor({
			contentEditor: { view: { dom: content } },
		})
		await hookHandle(wrapper).trigger("mouseenter")

		const panel = highlightPanels()[0] as HTMLElement | undefined
		expect(panel?.style.height).toBe("910px")
		expect(panel?.style.width).toBe("10px")
	})

	it("marks only the title while the activity timeline covers the content", async ({
		expect,
	}) => {
		const content = document.createElement("div")
		const measureContent = vi.spyOn(content, "getBoundingClientRect")
		useEditorStore().setActivityTimelineActive(true)
		const wrapper = await mountEditor({
			contentEditor: { view: { dom: content } },
		})
		await hookHandle(wrapper).trigger("mouseenter")

		expect(highlightPanels()).toHaveLength(1)
		expect(measureContent).not.toHaveBeenCalled()
	})

	it("clears the mark when the pointer leaves the hook handle", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		await hookHandle(wrapper).trigger("mouseenter")
		await hookHandle(wrapper).trigger("mouseleave")

		expect(highlightPanels()).toHaveLength(0)
	})

	it("clears the mark when a click elsewhere closes the menu", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		const handle = hookHandle(wrapper)
		await handle.trigger("pointerdown", { button: 0 })
		await handle.trigger("click")
		await nextTick()
		await handle.trigger("mouseleave")
		// the menu's outside-click listener is attached a task after it opens
		await new Promise((resolve) => setTimeout(resolve, 0))

		document.body.dispatchEvent(
			new PointerEvent("pointerdown", { bubbles: true, button: 0 }),
		)
		await flushPromises()

		expect(highlightPanels()).toHaveLength(0)
	})

	it("keeps the mark on when a click on the hovered handle closes the menu", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		const handle = hookHandle(wrapper)
		await handle.trigger("mouseenter")
		await handle.trigger("pointerdown", { button: 0 })
		await handle.trigger("click")
		await nextTick()

		await handle.trigger("pointerdown", { button: 0 })
		await handle.trigger("click")
		await nextTick()

		expect(handle.attributes("data-menu-open")).toBeUndefined()
		expect(handle.attributes("data-hovering")).toBe("")
		expect(highlightPanels()).toHaveLength(1)
	})

	it("marks the title when the hook handle takes keyboard focus", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		const handle = hookHandle(wrapper)
		vi.spyOn(handle.element, "matches").mockReturnValue(true)
		await handle.trigger("focus")

		expect(highlightPanels()).toHaveLength(1)
	})

	it("clears the mark when keyboard focus leaves the hook handle", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()
		const handle = hookHandle(wrapper)
		vi.spyOn(handle.element, "matches").mockReturnValue(true)
		await handle.trigger("focus")
		await handle.trigger("blur")

		expect(highlightPanels()).toHaveLength(0)
	})

	it("carries both the wide and the narrow hook handle glyph", async ({
		expect,
	}) => {
		// which of the two shows is a breakpoint the stylesheet decides, so
		// both are in the markup
		const wrapper = await mountEditor()

		expect(renderedIconNames(wrapper)).toEqual(
			expect.arrayContaining(["mingcute:leaf-line", "mingcute:dots-line"]),
		)
	})

	it("keeps the hook handle while a diff is on", async ({ expect }) => {
		const wrapper = await mountEditor({ target: makeBranch() })

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.text()).toContain(t("editor.hook-handle.screen-reader-hint"))
	})

	it("marks the changes to the page's own hooks while a diff is on", async ({
		expect,
	}) => {
		const wrapper = await mountEditor({
			target: makeBranch(),
			activeBranchHooks: [pageHook("https://new.test")],
			targetBranchHooks: [pageHook("https://old.test")],
		})

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.getComponent(HookDiffMarker).props()).toEqual(
			expect.objectContaining({
				count: { removed: 1, added: 1 },
				hookStatus: "fresh",
				lifted: false,
			}),
		)
		// the gap centres the pill under the 1.375rem hook button
		expect(wrapper.getComponent(HookDiffMarker).classes()).toContain(
			"lg:pr-1.75",
		)
	})

	it("leaves the page unmarked while the diff is off", async ({ expect }) => {
		const wrapper = await mountEditor({
			target: makeBranch(),
			activeBranchHooks: [pageHook("https://new.test")],
		})

		expect(wrapper.findComponent(HookDiffMarker).exists()).toBe(false)
	})

	it("leaves the page unmarked when its hooks did not change", async ({
		expect,
	}) => {
		const wrapper = await mountEditor({
			target: makeBranch(),
			activeBranchHooks: [pageHook("https://same.test")],
			targetBranchHooks: [pageHook("https://same.test")],
		})

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.findComponent(HookDiffMarker).exists()).toBe(false)
	})

	it("moves the page marker below the hook handle while the title is hovered", async ({
		expect,
	}) => {
		const wrapper = await mountEditor({
			target: makeBranch(),
			activeBranchHooks: [pageHook("https://new.test")],
		})
		useEditorStore().setReviewableDiffActive(true)
		await nextTick()
		await wrapper.get(".group\\/name-line").trigger("mouseenter")

		expect(wrapper.getComponent(HookDiffMarker).props("lifted")).toBe(true)
	})

	it("marks the page when one of its hooks has fired", async ({ expect }) => {
		const wrapper = await mountEditor({
			activeBranchHooks: [
				{
					id: "hook-1",
					type: DocumentHookType.URLWatcher,
					blockId: null,
					triggered: true,
					settings: { url: "https://oxynote.test" },
					state: {},
					status: "active",
				} as unknown as DocumentHook,
			],
		})

		expect(
			wrapper.find("[data-hook-status]").attributes("data-hook-status"),
		).toBe("triggered")
		expect(
			wrapper.find(".bg-hook-status-triggered").attributes("style"),
		).toBeUndefined()
	})

	it.for([
		{
			name: "colours the page's hook icon and bar as a warning when a hook's check failed",
			input: () => [{ ...pageHook("a.test"), status: FAILED_STATUS }],
			expected: {
				status: "needs-attention",
				bar: "bg-hook-status-needs-attention",
			},
		},
		{
			name: "stripes the page's hook icon and bar when one hook triggered and another failed",
			input: () => [
				{ ...pageHook("a.test"), triggered: true },
				{ ...pageHook("b.test"), status: FAILED_STATUS },
			],
			expected: { status: "mixed", bar: "bg-hook-status-mixed" },
		},
		{
			name: "ignores the hooks of blocks when it colours the page's hook icon and bar",
			input: () => [
				{ ...pageHook("a.test"), triggered: true },
				{ ...pageHook("b.test"), blockId: "block-1", status: FAILED_STATUS },
			],
			expected: { status: "triggered", bar: "bg-hook-status-triggered" },
		},
	])("$name", async ({ input, expected }, { expect }) => {
		const wrapper = await mountEditor({ activeBranchHooks: input() })
		const bar = wrapper.get(`.${expected.bar}`)

		expect(
			wrapper.find("[data-hook-status]").attributes("data-hook-status"),
		).toBe(expected.status)
		expect(bar.attributes("style")).toBeUndefined()
		expect(
			bar
				.classes()
				.filter((c) => Object.values(HOOK_BAR_STATUS_CLASS).includes(c)),
		).toEqual([expected.bar])
	})

	it("offers no review actions while the branch has none", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()

		expect(wrapper.text()).not.toContain(
			t("editor.name-editor.review-workflow.approve.title"),
		)
		expect(wrapper.text()).not.toContain(
			t("editor.name-editor.review-workflow.show-diff"),
		)
	})

	it("offers to approve a reviewable branch", async ({ expect }) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		const wrapper = await mountEditor()

		expect(wrapper.text()).toContain(
			t("editor.name-editor.review-workflow.approve.title"),
		)
		expect(wrapper.text()).toContain(
			t("editor.name-editor.review-workflow.show-diff"),
		)
	})

	it("offers to revoke an approval the reader already gave", async ({
		expect,
	}) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		seedQueryData(
			["documents", DOCUMENT_ID, "branches", BRANCH_ID, "reviewers"],
			[{ userId: ME, currentlyApproved: true }],
		)
		const wrapper = await mountEditor()

		expect(wrapper.text()).toContain(
			t("editor.name-editor.review-workflow.unapprove.title"),
		)
	})

	it("approves the branch", async ({ expect }) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		const calls = mockEndpoint(
			"PUT",
			`/api/documents/${DOCUMENT_ID}/branches/${BRANCH_ID}/review-approve`,
			() => null,
		)
		const wrapper = await mountEditor()
		vi.useFakeTimers()

		await findButtonByText(
			wrapper,
			t("editor.name-editor.review-workflow.approve.title"),
		).trigger("click")
		await vi.advanceTimersByTimeAsync(REVIEWABLE_ACTION_DELAY_MS)
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(calls[0]?.body).toEqual({ approved: true })
		expect(toast.custom).toHaveBeenCalledTimes(1)
	})

	it("warns when the approval fails", async ({ expect }) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		mockEndpoint(
			"PUT",
			`/api/documents/${DOCUMENT_ID}/branches/${BRANCH_ID}/review-approve`,
			(_c, event) => {
				setResponseStatus(event, 500)

				return { message: "boom" }
			},
		)
		const wrapper = await mountEditor()
		vi.useFakeTimers()

		await findButtonByText(
			wrapper,
			t("editor.name-editor.review-workflow.approve.title"),
		).trigger("click")
		await vi.advanceTimersByTimeAsync(REVIEWABLE_ACTION_DELAY_MS)
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
	})

	it("switches the action to merging the branch", async ({ expect }) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		const wrapper = await mountEditor()

		await openActionMenu(wrapper)
		menuItem(t("editor.name-editor.review-workflow.merge.title")).click()
		await nextTick()

		expect(wrapper.text()).toContain(
			t("editor.name-editor.review-workflow.merge.title"),
		)
	})

	it("offers a viewer of the document only the approval", async ({
		expect,
	}) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		seedDocumentRole(DOCUMENT_ID, "viewer")
		const wrapper = await mountEditor()

		expect
			.soft(
				findButtonByText(
					wrapper,
					t("editor.name-editor.review-workflow.approve.title"),
				).exists(),
			)
			.toBe(true)
		expect
			.soft(
				wrapper
					.findAll("button")
					.some((b) =>
						b
							.text()
							.includes(t("editor.name-editor.review-workflow.merge.title")),
					),
			)
			.toBe(false)
		expect
			.soft(
				wrapper
					.find(
						"[data-slot='button-group'] [data-slot='dropdown-menu-trigger']",
					)
					.exists(),
			)
			.toBe(false)
	})

	it("merges the branch", async ({ expect }) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		const calls = mockMergeEndpoint(() => null)
		// merging invalidates the branch and reviewer queries, which fetch
		// again before the mutation settles
		mockEndpoint("GET", `/api/documents/${DOCUMENT_ID}/branches`, () => [
			{ id: BRANCH_ID },
		])
		mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/branches/${BRANCH_ID}/reviewers`,
			() => [],
		)
		mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/branches/${TARGET_BRANCH_ID}/reviewers`,
			() => [],
		)
		// the header's tag queries are invalidated along with them
		mockEndpoint("GET", "/api/tags/tree", () => [])
		mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/branches/${BRANCH_ID}/tags`,
			() => [],
		)
		mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/branches/${TARGET_BRANCH_ID}/tags`,
			() => [],
		)
		const wrapper = await mountEditor()
		await openActionMenu(wrapper)
		menuItem(t("editor.name-editor.review-workflow.merge.title")).click()
		await nextTick()
		// the merge invalidates queries that fetch again, so the run is
		// left on the real clock rather than being stepped through
		await findButtonByText(
			wrapper,
			t("editor.name-editor.review-workflow.merge.title"),
		).trigger("click")

		await vi.waitFor(() => {
			expect(emittedFrom(wrapper, "branch-merged")).toEqual([[false]])
		}, WAIT_FOR_OPTIONS)
		expect(calls).toHaveLength(1)
	})

	it("shows only the access denied toast for a refused merge", async ({
		expect,
	}) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		const calls = mockMergeEndpoint((event) => refuseForRole(event))
		const wrapper = await mountEditor()
		await openActionMenu(wrapper)
		menuItem(t("editor.name-editor.review-workflow.merge.title")).click()
		await nextTick()
		vi.useFakeTimers()

		await findButtonByText(
			wrapper,
			t("editor.name-editor.review-workflow.merge.title"),
		).trigger("click")
		await vi.advanceTimersByTimeAsync(REVIEWABLE_ACTION_DELAY_MS)
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("general.errors.role-not-allowed") },
		])
	})

	it("neither merges nor approves once the target branch changes during the delay", async ({
		expect,
	}) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		const mergeCalls = mockMergeEndpoint(() => null)
		const approvalCalls = mockEndpoint(
			"PUT",
			`/api/documents/${DOCUMENT_ID}/branches/${BRANCH_ID}/review-approve`,
			() => null,
		)
		const wrapper = await mountEditor()
		await openActionMenu(wrapper)
		menuItem(t("editor.name-editor.review-workflow.merge.title")).click()
		await nextTick()
		vi.useFakeTimers()
		await findButtonByText(
			wrapper,
			t("editor.name-editor.review-workflow.merge.title"),
		).trigger("click")

		useEditorStore().updateTargetBranchId(makeXid("branchc"))
		await vi.advanceTimersByTimeAsync(REVIEWABLE_ACTION_DELAY_MS)
		await settleMutations()

		expect(mergeCalls).toHaveLength(0)
		expect(approvalCalls).toHaveLength(0)
		expect(toast.custom).toHaveBeenCalledTimes(0)
		expect(
			wrapper
				.get("[data-slot='button-group']")
				.findAll("button")
				.every((button) => button.attributes("disabled") === undefined),
		).toBe(true)
	})

	it("turns the diff on and off", async ({ expect }) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		const wrapper = await mountEditor({ target: makeBranch() })
		await wrapper.get("[role='switch']").trigger("click")

		expect(useEditorStore().reviewableDiffActive).toBe(true)
		expect(emittedFrom(wrapper, "diff-mode-changed")).toEqual([[true]])
	})

	it("turns the diff off when the branch stops being reviewable", async ({
		expect,
	}) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		await mountEditor({ target: makeBranch() })
		useEditorStore().setReviewableDiffActive(true)

		useEditorStore().setBranchReviewableActionsActive(false)
		await nextTick()

		expect(useEditorStore().reviewableDiffActive).toBe(false)
	})

	it("keeps the review action and the diff switch while the activity timeline is open", async ({
		expect,
	}) => {
		useEditorStore().setBranchReviewableActionsActive(true)
		useEditorStore().setActivityTimelineActive(true)
		const wrapper = await mountEditor({ target: makeBranch() })

		expect(wrapper.find("[data-slot='button-group']").exists()).toBe(true)
		expect(wrapper.find("[role='switch']").exists()).toBe(true)
	})

	it("shows the reviewers only when the page has more than one branch", async ({
		expect,
	}) => {
		seedQueryData(
			["documents", DOCUMENT_ID, "branches"],
			[{ id: BRANCH_ID }, { id: TARGET_BRANCH_ID }],
		)
		const wrapper = await mountEditor()

		expect(wrapper.findComponent(ReviewerList).exists()).toBe(true)
	})

	it("hides the reviewers for a page with a single branch", async ({
		expect,
	}) => {
		const wrapper = await mountEditor()

		expect(wrapper.findComponent(ReviewerList).exists()).toBe(false)
	})
})

function pageHook(url: string): DocumentHook {
	return {
		id: url,
		crossBranchId: url,
		type: DocumentHookType.URLWatcher,
		blockId: null,
		triggered: false,
		settings: { url: url },
		state: {},
		status: "active",
		createdAt: "2026-01-01",
	} as unknown as DocumentHook
}
