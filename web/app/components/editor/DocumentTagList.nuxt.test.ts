import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { enableAutoUnmount } from "@vue/test-utils"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	makeXid,
	mockDeferredEndpoint,
	mockEndpoint,
	runInApp,
} from "~/composables/api/test-helpers"
import useDocumentAPI from "~/composables/api/useDocumentAPI"
import DocumentTagList from "./DocumentTagList.vue"
import TagPill from "./TagPill.vue"
import ColorSelect from "../ColorSelect.vue"
import {
	clearTeleportedOverlays,
	mockResourceManagers,
	mountUnderSidebarProvider,
	raisedToasts,
	refuseForRole,
	renderedIconNames,
	seedAuthOrganization,
	seedAuthSession,
	seedDocumentRole,
	settleMutations,
	t,
	WAIT_FOR_OPTIONS,
} from "../test-helpers"
import type WsState from "~/utils/websocket"
import type { TopicMessage } from "~/utils/websocket"
import { makeWsBranchTagsChangeTopic, PALETTE_COLORS } from "~/utils"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const DOC_ID = makeXid("doc")
const BRANCH_ID = makeXid("br")
const TAG_A = makeXid("taga")
const TAG_B = makeXid("tagb")
const TAG_C = makeXid("tagc")
const TAG_D = makeXid("tagd")
const BRANCH_TAGS_URL = `/api/documents/${DOC_ID}/branches/${BRANCH_ID}/tags`
const TARGET_ID = makeXid("target")
const TARGET_TAGS_URL = `/api/documents/${DOC_ID}/branches/${TARGET_ID}/tags`

type TestDocument = ReturnType<typeof makeDoc>

function makeDoc(id: string) {
	return {
		id: id,
		documentName: "Runbook",
		icon: "lucide:file",
		protected: false,
		children: null,
	}
}

function makeTag(
	id: string,
	tagName: string,
	color: string,
	documents: TestDocument[] = [],
) {
	return {
		id: id,
		tagName: tagName,
		color: color,
		hidden: false,
		documents: documents,
	}
}

// the tree says which tags exist and the branch endpoint which of them the
// active branch carries, so each test states both
function stubTags(tags: unknown[], carried: string[] = []) {
	mockEndpoint("GET", "/api/tags/tree", () => tags)
	mockEndpoint("GET", BRANCH_TAGS_URL, () => carried)
}

function seedMember() {
	seedAuthSession({ id: "u1" })
	seedAuthOrganization({
		id: "org-1",
		name: "Acme Corp",
		members: [
			{ id: "m1", userId: "u1", role: "member", user: { name: "Ada" } },
		],
		invitations: [],
	})
}

async function mountTags() {
	const wrapper = await mountUnderSidebarProvider(DocumentTagList)
	await settleMutations()

	return wrapper
}

async function openPicker(wrapper: Awaited<ReturnType<typeof mountTags>>) {
	await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")
	await settleMutations()
}

// the picker is portalled out of the wrapper, so everything inside it is
// reached through the document rather than through the mount
function pickerItems() {
	return Array.from(
		document.body.querySelectorAll<HTMLElement>(
			"[data-slot='dropdown-menu-content'] [data-slot='dropdown-menu-item']",
		),
	)
}

function pickerRows() {
	return pickerItems().map((el) => el.textContent.trim())
}

// the only button in the menu is the swatch opening the colour picker
function colorTrigger(): HTMLElement {
	const button = document.body.querySelector<HTMLElement>(
		"[data-slot='dropdown-menu-content'] button",
	)
	if (!button) {
		throw new Error("the picker has no colour trigger")
	}

	return button
}

function pickerInput(): HTMLInputElement {
	const input = document.body.querySelector<HTMLInputElement>(
		"[data-slot='dropdown-menu-content'] input",
	)
	if (!input) {
		throw new Error("the picker has no search input")
	}

	return input
}

function pressEnter() {
	pickerInput().dispatchEvent(
		new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
	)
}

async function search(text: string) {
	const input = pickerInput()
	input.value = text
	input.dispatchEvent(new Event("input", { bubbles: true }))
	await nextTick()
}

// the picker is teleported into the shared <body> and the editor store is
// an app-wide singleton every mount in the file shares
describe("<DocumentTagList>", { concurrent: false }, () => {
	// the picker keeps a portalled body alive past its test, which would
	// answer the next test's lookups
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		clearTeleportedOverlays()
		vi.mocked(toast.custom).mockReset()
		useEditorStore().activeDocumentId = DOC_ID
		useEditorStore().activeBranchId = BRANCH_ID
		useEditorStore().setActiveBranchProtected(false)
		useEditorStore().setActiveBranchReadOnly(false)
		useEditorStore().updateTargetBranchId(null)
		useEditorStore().setReviewableDiffActive(false)
		seedDocumentRole(DOC_ID, "editor")
	})

	afterEach(disposeMockEndpoints)
	afterEach(() => {
		useWebSocketStateStore().state = null
	})

	// stubSocket stands in for the socket, handing back every handler a
	// mount subscribes so a test can fire the server's message itself
	function stubSocket() {
		const handlers: ((message: TopicMessage) => void)[] = []
		const subscribe = vi.fn(
			(_topic: string, handler: (message: TopicMessage) => void) => {
				handlers.push(handler)

				return () => undefined
			},
		)
		useWebSocketStateStore().state = {
			subscribe: subscribe,
		} as unknown as WsState

		return { handlers, subscribe }
	}

	it("labels the row", async ({ expect }) => {
		stubTags([])
		const wrapper = await mountTags()

		expect(wrapper.text()).toContain(t("editor.tags.label"))
	})

	it("refetches the branch's tags when the server says they changed", async ({
		expect,
	}) => {
		mockEndpoint("GET", "/api/tags/tree", () => [
			makeTag(TAG_A, "Production", "green"),
		])
		const calls = mockEndpoint("GET", BRANCH_TAGS_URL, () => [TAG_A])
		const { handlers, subscribe } = stubSocket()
		await mountTags()

		await vi.waitFor(() => {
			expect(calls.length).toBeGreaterThan(0)
		}, WAIT_FOR_OPTIONS)
		const before = calls.length
		handlers.forEach((handler) => {
			handler({ type: "event", payload: { branchId: BRANCH_ID } })
		})
		await vi.waitFor(() => {
			expect(calls.length).toBeGreaterThan(before)
		}, WAIT_FOR_OPTIONS)
		expect(subscribe).toHaveBeenCalledTimes(1)
		expect(subscribe.mock.calls[0]?.[0]).toBe(
			makeWsBranchTagsChangeTopic(DOC_ID),
		)
	})

	it("leaves the list alone when another branch's tags changed", async ({
		expect,
	}) => {
		mockEndpoint("GET", "/api/tags/tree", () => [
			makeTag(TAG_A, "Production", "green"),
		])
		const calls = mockEndpoint("GET", BRANCH_TAGS_URL, () => [TAG_A])
		const { handlers } = stubSocket()
		await mountTags()

		await vi.waitFor(() => {
			expect(calls.length).toBeGreaterThan(0)
		}, WAIT_FOR_OPTIONS)
		const before = calls.length
		handlers.forEach((handler) => {
			handler({ type: "event", payload: { branchId: makeXid("other") } })
		})
		await settleMutations()

		expect(calls.length).toBe(before)
	})

	it("loads the target's tags before the diff is turned on", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")], [TAG_A])
		const targetCalls = mockEndpoint("GET", TARGET_TAGS_URL, () => [])
		useEditorStore().updateTargetBranchId(TARGET_ID)
		await mountTags()

		expect(targetCalls).toHaveLength(1)
	})

	it("refetches the target's tags when the server says they changed", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")], [TAG_A])
		const targetCalls = mockEndpoint("GET", TARGET_TAGS_URL, () => [])
		useEditorStore().updateTargetBranchId(TARGET_ID)
		const { handlers } = stubSocket()

		await mountTags()

		await vi.waitFor(() => {
			expect(targetCalls.length).toBeGreaterThan(0)
		}, WAIT_FOR_OPTIONS)
		const before = targetCalls.length
		handlers.forEach((handler) => {
			handler({ type: "event", payload: { branchId: TARGET_ID } })
		})
		await vi.waitFor(() => {
			expect(targetCalls.length).toBeGreaterThan(before)
		}, WAIT_FOR_OPTIONS)
	})

	it("refetches the tags of both branches when events may have been missed", async ({
		expect,
	}) => {
		mockEndpoint("GET", "/api/tags/tree", () => [
			makeTag(TAG_A, "Production", "green"),
		])
		const calls = mockEndpoint("GET", BRANCH_TAGS_URL, () => [TAG_A])
		const targetCalls = mockEndpoint("GET", TARGET_TAGS_URL, () => [])
		useEditorStore().updateTargetBranchId(TARGET_ID)
		const { handlers } = stubSocket()
		await mountTags()

		await vi.waitFor(() => {
			expect(calls.length).toBeGreaterThan(0)
			expect(targetCalls.length).toBeGreaterThan(0)
		}, WAIT_FOR_OPTIONS)
		const before = calls.length
		const targetBefore = targetCalls.length
		handlers.forEach((handler) => {
			handler({ type: "missed" })
		})
		await vi.waitFor(() => {
			expect(calls.length).toBeGreaterThan(before)
			expect(targetCalls.length).toBeGreaterThan(targetBefore)
		}, WAIT_FOR_OPTIONS)
	})

	it("subscribes to nothing while no document is open", async ({ expect }) => {
		useEditorStore().activeDocumentId = null
		stubTags([])
		const { subscribe } = stubSocket()
		await mountTags()

		expect(subscribe).toHaveBeenCalledTimes(0)
	})

	it("shows a pill for every tag the branch carries", async ({ expect }) => {
		stubTags(
			[
				makeTag(TAG_A, "Production", "green"),
				makeTag(TAG_B, "Staging", "orange"),
			],
			[TAG_A],
		)
		const wrapper = await mountTags()

		expect(wrapper.findAllComponents(TagPill).map((p) => p.text())).toEqual([
			"Production",
		])
	})

	it("shows the tags main took from a merged draft after switching back", async ({
		expect,
	}) => {
		// main carries Production; the draft carries Staging too. Merging
		// the draft hands Staging to main, and the header has to show it
		// once main is open again rather than the list it had before
		const DRAFT_ID = makeXid("draft")
		const mainTags = [TAG_A]
		mockEndpoint("GET", "/api/tags/tree", () => [
			makeTag(TAG_A, "Production", "green"),
			makeTag(TAG_B, "Staging", "orange"),
		])
		mockEndpoint("GET", BRANCH_TAGS_URL, () => mainTags)
		mockEndpoint(
			"GET",
			`/api/documents/${DOC_ID}/branches/${DRAFT_ID}/tags`,
			() => [TAG_A, TAG_B],
		)
		mockEndpoint(
			"PUT",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/merge`,
			() => {
				mainTags.push(TAG_B)

				return null
			},
		)
		// the page remounts the header on every branch switch
		const onMain = await mountTags()
		expect(onMain.findAllComponents(TagPill).map((p) => p.text())).toEqual([
			"Production",
		])
		onMain.unmount()

		useEditorStore().activeBranchId = DRAFT_ID
		const onDraft = await mountTags()
		expect(onDraft.findAllComponents(TagPill).map((p) => p.text())).toEqual([
			"Production",
			"Staging",
		])

		const documentAPI = runInApp(() => useDocumentAPI())
		await documentAPI.mergeDocumentBranches.mutateAsync({
			docId: DOC_ID,
			fromBranchId: DRAFT_ID,
			toBranchId: BRANCH_ID,
		})
		onDraft.unmount()

		useEditorStore().activeBranchId = BRANCH_ID
		const backOnMain = await mountTags()

		expect(backOnMain.findAllComponents(TagPill).map((p) => p.text())).toEqual([
			"Production",
			"Staging",
		])
	})

	it("draws the active branch's tags rather than the default branch's", async ({
		expect,
	}) => {
		// the tree lists the document under Production through its default
		// branch; the active branch carries Staging alone
		stubTags(
			[
				makeTag(TAG_A, "Production", "green", [makeDoc(DOC_ID)]),
				makeTag(TAG_B, "Staging", "orange"),
			],
			[TAG_B],
		)
		const wrapper = await mountTags()

		expect(wrapper.findAllComponents(TagPill).map((p) => p.text())).toEqual([
			"Staging",
		])
	})

	it("offers a plus button while the document carries none", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		const wrapper = await mountTags()

		expect(wrapper.findAllComponents(TagPill)).toHaveLength(0)
		expect(renderedIconNames(wrapper)).toContain("lucide:plus")
	})

	it("fills up to the ceiling when the row has room", async ({ expect }) => {
		// the row sizes to its content, so its own width is narrower than the
		// pills need — the space up to the group's edge is what counts
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
			left: 0,
			top: 0,
			right: 2000,
			bottom: 24,
			width: 2000,
			height: 24,
			x: 0,
			y: 0,
			toJSON: () => ({}),
		})
		vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(200)
		vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(300)
		const tags = ["a", "b", "c", "d", "e"].map((n) =>
			makeTag(makeXid(`t${n}`), `Tag ${n}`, "green"),
		)
		stubTags(
			tags,
			tags.map((tag) => tag.id),
		)
		const wrapper = await mountTags()

		const pills = wrapper.findAllComponents(TagPill)
		expect(pills.map((p) => p.text())).toEqual([
			"Tag a",
			"Tag b",
			"Tag c",
			"Tag d",
			t("editor.tags.overflow", { count: 1 }),
		])
		// with several pills up, each keeps its natural width so the row
		// overflows measurably
		expect(pills[0]?.classes()).toContain("shrink-0")
	})

	it("shows fewer tags than the ceiling when the row is narrow", async ({
		expect,
	}) => {
		// happy-dom lays nothing out: every box sits at the origin, so the
		// group's right edge is the boundary and the trigger needs more than
		// the space up to it
		vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue({
			left: 0,
			top: 0,
			right: 140,
			bottom: 24,
			width: 140,
			height: 24,
			x: 0,
			y: 0,
			toJSON: () => ({}),
		})
		vi.spyOn(HTMLElement.prototype, "scrollWidth", "get").mockReturnValue(400)
		const tags = ["a", "b", "c", "d", "e"].map((n) =>
			makeTag(makeXid(`t${n}`), `Tag ${n}`, "green"),
		)
		stubTags(
			tags,
			tags.map((tag) => tag.id),
		)
		const wrapper = await mountTags()

		const pills = wrapper.findAllComponents(TagPill)
		expect(pills.map((p) => p.text())).toEqual([
			"Tag a",
			t("editor.tags.overflow", { count: 4 }),
		])
		// the last pill left has nothing to give way to, so it truncates
		// rather than pushing the counter out of the row
		expect(pills[0]?.classes()).toContain("min-w-0")
		expect(pills[1]?.classes()).toContain("shrink-0")
	})

	it("collapses past the fourth tag into a counter", async ({ expect }) => {
		const tags = ["a", "b", "c", "d", "e"].map((n) =>
			makeTag(makeXid(`t${n}`), `Tag ${n}`, "green"),
		)
		stubTags(
			tags,
			tags.map((tag) => tag.id),
		)
		const wrapper = await mountTags()

		expect(wrapper.findAllComponents(TagPill).map((p) => p.text())).toEqual([
			"Tag a",
			"Tag b",
			"Tag c",
			"Tag d",
			t("editor.tags.overflow", { count: 1 }),
		])
	})

	it("ticks the tags the branch already carries", async ({ expect }) => {
		stubTags(
			[
				makeTag(TAG_A, "Production", "green"),
				makeTag(TAG_B, "Staging", "orange"),
			],
			[TAG_A],
		)
		const wrapper = await mountTags()
		await openPicker(wrapper)
		const ticks = pickerItems().map(
			(el) => !!el.querySelector(".i-lucide\\:check"),
		)

		expect(ticks).toEqual([true, false])
	})

	it("attaches a tag the branch does not carry", async ({ expect }) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		const calls = mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
		const wrapper = await mountTags()
		await openPicker(wrapper)

		pickerItems()[0]?.click()
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(calls[0]?.body).toEqual({ tagId: TAG_A })
	})

	it("attaches a tag for an editor on a read-only connection", async ({
		expect,
	}) => {
		useEditorStore().setActiveBranchReadOnly(true)
		stubTags([makeTag(TAG_A, "Production", "green")])
		const calls = mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
		const wrapper = await mountTags()
		await openPicker(wrapper)

		pickerItems()[0]?.click()
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(calls[0]?.body).toEqual({ tagId: TAG_A })
	})

	it("toggles nothing from the picker for a viewer of the document", async ({
		expect,
	}) => {
		seedDocumentRole(DOC_ID, "viewer")
		stubTags(
			[
				makeTag(TAG_A, "Production", "green"),
				makeTag(TAG_B, "Staging", "orange"),
			],
			[TAG_A],
		)
		const assigned = mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
		const unassigned = mockEndpoint(
			"DELETE",
			`${BRANCH_TAGS_URL}/${TAG_A}`,
			() => ({}),
		)
		const wrapper = await mountTags()
		await openPicker(wrapper)

		pickerItems().forEach((el) => {
			el.click()
		})
		await settleMutations()

		expect(assigned).toHaveLength(0)
		expect(unassigned).toHaveLength(0)
	})

	it("shows only the access denied toast for a refused attachment", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		mockEndpoint("POST", BRANCH_TAGS_URL, (_call, event) =>
			refuseForRole(event),
		)
		const wrapper = await mountTags()
		await openPicker(wrapper)

		pickerItems()[0]?.click()
		await settleMutations()

		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("general.errors.role-not-allowed") },
		])
	})

	it("keeps one trigger element across the first attachment", async ({
		expect,
	}) => {
		// the open popover anchors to the trigger element, so swapping the
		// plus button out for the pills strands the panel in the page corner
		const carried: string[] = []
		stubTags([makeTag(TAG_A, "Production", "green")], carried)
		mockEndpoint("POST", BRANCH_TAGS_URL, () => {
			carried.push(TAG_A)

			return {}
		})
		const wrapper = await mountTags()
		await openPicker(wrapper)
		const trigger = wrapper.get("[data-slot='dropdown-menu-trigger']").element

		pickerItems()[0]?.click()
		await settleMutations()

		expect(wrapper.findAllComponents(TagPill)).toHaveLength(1)
		expect(wrapper.get("[data-slot='dropdown-menu-trigger']").element).toBe(
			trigger,
		)
	})

	it("detaches a tag the branch already carries", async ({ expect }) => {
		stubTags([makeTag(TAG_A, "Production", "green")], [TAG_A])
		const calls = mockEndpoint(
			"DELETE",
			`${BRANCH_TAGS_URL}/${TAG_A}`,
			() => ({}),
		)
		const wrapper = await mountTags()
		await openPicker(wrapper)

		pickerItems()[0]?.click()
		await settleMutations()

		expect(calls).toHaveLength(1)
	})

	it("narrows the list to what was typed", async ({ expect }) => {
		stubTags([
			makeTag(TAG_A, "Production", "green"),
			makeTag(TAG_B, "Staging", "orange"),
		])
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("stag")

		expect(pickerRows().filter((row) => row.includes("Staging"))).toHaveLength(
			1,
		)
		expect(pickerRows().filter((row) => row.includes("Production"))).toEqual([])
	})

	it("reopens with the search box empty", async ({ expect }) => {
		stubTags([
			makeTag(TAG_A, "Production", "green"),
			makeTag(TAG_B, "Staging", "orange"),
		])
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("stag")

		await openPicker(wrapper)
		await openPicker(wrapper)

		expect(pickerInput().value).toBe("")
		expect(pickerRows()).toEqual(["Production", "Staging"])
	})

	it("hints at creation while nothing is typed", async ({ expect }) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		const wrapper = await mountTags()
		await openPicker(wrapper)

		expect(
			document.body.querySelector("[data-slot='dropdown-menu-content']")
				?.textContent,
		).toContain(t("editor.tags.create-hint"))
		expect(pickerInput().placeholder).toBe(t("editor.tags.search-placeholder"))
	})

	it("creates the typed tag and attaches it in one go", async ({ expect }) => {
		// core answers the refetch that follows a creation with the new tag,
		// which is what the assignment then looks itself up in
		const tree = [makeTag(TAG_A, "Production", "green")]
		stubTags(tree)
		const created = mockEndpoint("POST", "/api/tags", () => {
			tree.push(makeTag(TAG_B, "Rollout", "red"))

			return { id: TAG_B }
		})
		const assigned = mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
		vi.spyOn(Math, "random").mockReturnValue(0)
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("Rollout")

		const createRow = pickerItems().find((el) =>
			el.textContent.includes(t("editor.tags.create")),
		)
		createRow?.click()
		await settleMutations()

		// the pinned draw suggests the first colour no tag holds yet
		expect(created[0]?.body).toEqual({
			tagName: "Rollout",
			color: "red",
		})
		expect(assigned[0]?.body).toEqual({ tagId: TAG_B })
	})

	it("shows only the access denied toast for a refused creation", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		mockEndpoint("POST", "/api/tags", (_call, event) => refuseForRole(event))
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("Rollout")

		pickerItems()
			.find((el) => el.textContent.includes(t("editor.tags.create")))
			?.click()
		await settleMutations()

		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("general.errors.role-not-allowed") },
		])
	})

	it("creates the typed tag on enter in the search box", async ({ expect }) => {
		const tree = [makeTag(TAG_A, "Production", "green")]
		stubTags(tree)
		const created = mockEndpoint("POST", "/api/tags", () => {
			tree.push(makeTag(TAG_B, "Rollout", "red"))

			return { id: TAG_B }
		})
		const assigned = mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
		vi.spyOn(Math, "random").mockReturnValue(0)
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("Rollout")

		pressEnter()
		await settleMutations()

		expect(created[0]?.body).toEqual({
			tagName: "Rollout",
			color: "red",
		})
		expect(assigned[0]?.body).toEqual({ tagId: TAG_B })
	})

	it("keeps the other tags listed while the new one is still in flight", async ({
		expect,
	}) => {
		// the create settles only once the refetch behind it has, so a slow
		// request leaves the list on screen for as long as it takes
		stubTags([makeTag(TAG_A, "Production", "green")])
		const created = mockDeferredEndpoint("POST", "/api/tags")
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("Rollout")

		pressEnter()
		await created.reached
		await nextTick()

		expect(pickerRows()).toEqual(["Production", "Rollout"])
	})

	it("scrolls the list down to the tag it just appended", async ({
		expect,
	}) => {
		// happy-dom lays nothing out, so the list reports a height for the
		// scroll to aim at
		vi.spyOn(HTMLElement.prototype, "scrollHeight", "get").mockReturnValue(500)
		stubTags([makeTag(TAG_A, "Production", "green")])
		mockEndpoint("POST", "/api/tags", () => ({ id: TAG_B }))
		mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("Rollout")

		pressEnter()
		await nextTick()

		expect(pickerItems()[0]?.parentElement?.scrollTop).toBe(500)
	})

	it("creates nothing on enter for a name that already exists", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		const created = mockEndpoint("POST", "/api/tags", () => ({ id: TAG_B }))
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("production")

		pressEnter()
		await settleMutations()

		expect(created).toHaveLength(0)
	})

	it("offers the shared colour picker on the create row", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("Rollout")

		const swatches = wrapper.findComponent(ColorSelect)
		expect(swatches.exists()).toBe(false)

		colorTrigger().click()
		await nextTick()

		// the swatch popover holds one button per palette colour
		expect(
			document.body.querySelectorAll("[data-slot='popover-content'] button"),
		).toHaveLength(PALETTE_COLORS.length)
	})

	it("offers a member who does not manage tags no way to create one", async ({
		expect,
	}) => {
		seedMember()
		const accessCalls = mockResourceManagers()
		stubTags([makeTag(TAG_A, "Production", "green")])
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("runbooks")

		expect
			.soft(pickerRows().filter((row) => row.includes(t("editor.tags.create"))))
			.toEqual([])
		expect
			.soft(
				document.body.querySelector("[data-slot='dropdown-menu-content']")
					?.textContent,
			)
			.not.toContain(t("editor.tags.create-hint"))
		expect
			.soft(pickerInput().placeholder)
			.toBe(t("editor.tags.search-only-placeholder"))
		expect.soft(accessCalls).toHaveLength(1)
	})

	it("offers a member who manages tags a row to create one", async ({
		expect,
	}) => {
		seedMember()
		const accessCalls = mockResourceManagers(["tags"])
		stubTags([makeTag(TAG_A, "Production", "green")])
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("runbooks")

		expect
			.soft(pickerRows().filter((row) => row.includes(t("editor.tags.create"))))
			.toHaveLength(1)
		expect.soft(accessCalls).toHaveLength(1)
	})

	it("offers no create row for a name that already exists", async ({
		expect,
	}) => {
		stubTags([makeTag(TAG_A, "Production", "green")])
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("production")

		expect(
			pickerRows().filter((row) => row.includes(t("editor.tags.create"))),
		).toEqual([])
	})

	it("lists only the active tags on a protected branch", async ({ expect }) => {
		useEditorStore().setActiveBranchProtected(true)
		stubTags(
			[
				makeTag(TAG_A, "Production", "green"),
				makeTag(TAG_B, "Staging", "orange"),
			],
			[TAG_A],
		)
		const wrapper = await mountTags()
		await openPicker(wrapper)

		expect(pickerRows()).toEqual(["Production"])
		// a row that toggles nothing does not react to the pointer
		expect(pickerItems()[0]?.classList).toContain("focus:bg-transparent")
		expect(pickerItems()[0]?.classList).toContain("active:bg-transparent")
		expect(pickerInput().placeholder).toBe(
			t("editor.tags.search-only-placeholder"),
		)
		expect(
			document.body.querySelector("[data-slot='dropdown-menu-content']")
				?.textContent,
		).not.toContain(t("editor.tags.create-hint"))
	})

	it.for([
		{
			name: "says so when a search on a protected branch finds nothing",
			carried: [TAG_B],
			query: "prod",
		},
		{
			name: "says so when a protected branch carries no tags",
			carried: [],
			query: "",
		},
	])("$name", async ({ carried, query }, { expect }) => {
		useEditorStore().setActiveBranchProtected(true)
		stubTags([makeTag(TAG_B, "Staging", "orange")], carried)
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search(query)

		expect(pickerRows()).toEqual([])
		expect(
			document.body.querySelector("[data-slot='dropdown-menu-content']")
				?.textContent,
		).toContain(t("editor.tags.no-results"))
	})

	it("toggles nothing from the picker on a protected branch", async ({
		expect,
	}) => {
		useEditorStore().setActiveBranchProtected(true)
		stubTags(
			[
				makeTag(TAG_A, "Production", "green"),
				makeTag(TAG_B, "Staging", "orange"),
			],
			[TAG_A],
		)
		const assigned = mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
		const unassigned = mockEndpoint(
			"DELETE",
			`${BRANCH_TAGS_URL}/${TAG_A}`,
			() => ({}),
		)
		const wrapper = await mountTags()
		await openPicker(wrapper)

		pickerItems().forEach((el) => {
			el.click()
		})
		await settleMutations()

		expect(assigned).toHaveLength(0)
		expect(unassigned).toHaveLength(0)
	})

	it("creates nothing on a protected branch", async ({ expect }) => {
		useEditorStore().setActiveBranchProtected(true)
		stubTags([makeTag(TAG_A, "Production", "green")])
		const created = mockEndpoint("POST", "/api/tags", () => ({ id: TAG_B }))
		const wrapper = await mountTags()
		await openPicker(wrapper)
		await search("Rollout")

		pressEnter()
		await settleMutations()

		expect(created).toHaveLength(0)
		expect(
			pickerRows().filter((row) => row.includes(t("editor.tags.create"))),
		).toEqual([])
	})

	describe("when the diff is shown", { concurrent: false }, () => {
		// the active branch carries Production and Staging, the target
		// Production and Incidents. Neither carries Runbook
		beforeEach(() => {
			stubTags(
				[
					makeTag(TAG_A, "Production", "green"),
					makeTag(TAG_B, "Staging", "orange"),
					makeTag(TAG_C, "Incidents", "blue"),
					makeTag(TAG_D, "Runbook", "red"),
				],
				[TAG_A, TAG_B],
			)
			mockEndpoint("GET", TARGET_TAGS_URL, () => [TAG_A, TAG_C])
			useEditorStore().updateTargetBranchId(TARGET_ID)
			useEditorStore().setReviewableDiffActive(true)
		})

		it("counts the tags added and removed against the target", async ({
			expect,
		}) => {
			const wrapper = await mountTags()

			expect(wrapper.get(".bg-diff-removed").text()).toBe(
				t("editor.diff-change-marker.removed", { count: 1 }),
			)
			expect(wrapper.get(".bg-diff-added").text()).toBe(
				t("editor.diff-change-marker.added", { count: 1 }),
			)
			expect(wrapper.findAllComponents(TagPill).map((p) => p.text())).toEqual([
				"Production",
				"Staging",
			])
		})

		it("lists and marks the active and removed tags in the picker", async ({
			expect,
		}) => {
			const wrapper = await mountTags()
			await openPicker(wrapper)

			const items = pickerItems()
			const marks = items.map((el) => {
				if (el.classList.contains("bg-diff-added/30")) {
					return "added"
				}

				if (el.classList.contains("bg-diff-removed/30")) {
					return "removed"
				}

				return "unchanged"
			})
			expect(marks).toEqual(["unchanged", "added", "removed"])
			expect(pickerRows().map((row) => row.replace(/\s+/g, ""))).toEqual([
				"Production",
				`${t("editor.tags.diff.added-sign")}Staging${t("editor.tags.diff.added")}`,
				`${t("editor.tags.diff.removed-sign")}Incidents${t("editor.tags.diff.removed")}`,
			])
			// the tints fill the menu's usual inset rounded rows
			expect(items[0]?.parentElement?.classList).not.toContain("-mx-1")
			expect(items.map((el) => el.classList.contains("rounded-none"))).toEqual([
				false,
				false,
				false,
			])
			// a row keeps its tint under the pointer, since it toggles nothing
			expect(
				items.map((el) =>
					Array.from(el.classList).filter((c) => /^(focus|active):bg-/.test(c)),
				),
			).toEqual([
				["focus:bg-transparent", "active:bg-transparent"],
				["focus:bg-diff-added/30", "active:bg-diff-added/30"],
				["focus:bg-diff-removed/30", "active:bg-diff-removed/30"],
			])
		})

		it("keeps no sign column when no tag was added or removed", async ({
			expect,
		}) => {
			mockEndpoint("GET", TARGET_TAGS_URL, () => [TAG_A, TAG_B])
			const wrapper = await mountTags()
			await openPicker(wrapper)

			expect(pickerRows()).toEqual(["Production", "Staging"])
			expect(pickerItems().map((el) => !!el.querySelector(".w-2"))).toEqual([
				false,
				false,
			])
		})

		it("toggles nothing from the picker", async ({ expect }) => {
			const assigned = mockEndpoint("POST", BRANCH_TAGS_URL, () => ({}))
			const unassigned = mockEndpoint(
				"DELETE",
				`${BRANCH_TAGS_URL}/${TAG_A}`,
				() => ({}),
			)
			const wrapper = await mountTags()
			await openPicker(wrapper)

			pickerItems().forEach((el) => {
				el.click()
			})
			await settleMutations()

			expect(assigned).toHaveLength(0)
			expect(unassigned).toHaveLength(0)
		})

		it("shows no counter once the diff is turned off", async ({ expect }) => {
			const wrapper = await mountTags()

			useEditorStore().setReviewableDiffActive(false)
			await nextTick()

			expect(wrapper.find(".bg-diff-removed").exists()).toBe(false)
			expect(wrapper.find(".bg-diff-added").exists()).toBe(false)
		})
	})
})
