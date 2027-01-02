import { mockNuxtImport } from "@nuxt/test-utils/runtime"
import { enableAutoUnmount } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { shallowRef } from "vue"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import DocumentHeader from "./DocumentHeader.vue"
import {
	at,
	clearTeleportedOverlays,
	findButtonByText,
	menuItem,
	openSubMenu,
	mountUnderSidebarProvider,
	raisedToasts,
	refuseForRole,
	renderedIconNames,
	seedAuthOrganization,
	seedCapabilities,
	seedDocumentRole,
	seedPersistentState,
	settleMutations,
	stubViewportMatches,
	t,
	teleportedButton,
	WAIT_FOR_OPTIONS,
} from "./test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// happy-dom computes no padding, so a real measurement would be NaN
mockNuxtImport("useElementSize", () => () => ({
	width: shallowRef(0),
	height: shallowRef(0),
}))

const DOC_ID = "doc1".padEnd(20, "0")
const MAIN_BRANCH = "main".padEnd(20, "0")
const DRAFT_BRANCH = "draft".padEnd(20, "0")
// a branch that is still being created has a temporary id, one character
// longer than the id the server gives it
const UNSAVED_DRAFT_BRANCH = "draft".padEnd(21, "0")
// the divider between the document options and the assistant button is a
// bare div, and the header draws no other one
const ASSISTANT_SEPARATOR_SELECTOR = "div.w-px"

const BREADCRUMBS = [
	{ id: DOC_ID, name: "Runbook", href: "/Runbook", icon: "lucide:file" },
]

// the branch mutations invalidate the branch list and the document tree on
// success; without endpoints behind them the refetch rejects and takes the
// mutation down with it
let branches: unknown[] = []

// the timestamp tooltip lists who viewed the branch once it opens
let views: unknown[] = []

function seedBranches(list: unknown[]) {
	branches = list
	seedQueryData(["documents", DOC_ID, "branches"], list)
}

function mainOnly() {
	seedBranches([{ branchId: MAIN_BRANCH, branch: "main", default: true }])
}

function mainAndDraft() {
	seedBranches([
		{ branchId: MAIN_BRANCH, branch: "main", default: true },
		{ branchId: DRAFT_BRANCH, branch: "draft", default: false },
	])
}

function mountHeader(props: Record<string, unknown> = {}) {
	return mountUnderSidebarProvider(DocumentHeader, {
		props: {
			allInitialSectionsLoaded: true,
			breadcrumbs: BREADCRUMBS,
			timestamps: null,
			...props,
		},
	})
}

async function openOptionsMenu(
	wrapper: Awaited<ReturnType<typeof mountHeader>>,
) {
	await findButtonByText(
		wrapper,
		t("editor.navbar.open-document-options"),
	).trigger("click")
}

function activityTimelineToggle(
	wrapper: Awaited<ReturnType<typeof mountHeader>>,
) {
	return findButtonByText(wrapper, t("editor.navbar.toggle-activity-timeline"))
}

function menuItemTexts() {
	return Array.from(
		document.body.querySelectorAll<HTMLElement>("[role^='menuitem']"),
	).map((el) => el.textContent.trim())
}

// the editor store, the query cache and the vue-sonner module mock are all
// app-wide singletons every mount in the file shares, and the menus are
// teleported into the shared <body>
describe("<DocumentHeader>", { concurrent: false }, () => {
	// the reviewability modal stays mounted and patches its teleported
	// dialog after the test
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		mockEndpoint("GET", `/api/documents/${DOC_ID}/branches`, () => branches)
		mockEndpoint("GET", "/api/documents/tree", () => [])
		views = []
		mockEndpoint(
			"GET",
			`/api/documents/${DOC_ID}/branches/${MAIN_BRANCH}/views`,
			() => views,
		)

		const editorStore = useEditorStore()
		editorStore.activeDocumentId = DOC_ID
		seedDocumentRole(DOC_ID, "admin")
		editorStore.activeBranchId = MAIN_BRANCH
		editorStore.mappedDefaultBranchId = MAIN_BRANCH
		editorStore.aiAssistantOpen = false
		editorStore.setActivityTimelineActive(false)
		useEditorMeta().setEditable(true)
		seedPersistentState("editor-compact-view", true)
		editorStore.updateMainAreaWidth(0)
		editorStore.setActiveBranchProtected(false)
	})

	afterEach(() => {
		vi.useRealTimers()
		disposeMockEndpoints()
		// the options menus teleport into the shared <body> and their ids
		// repeat across mounts, so a leftover would answer the next lookup
		clearTeleportedOverlays()
	})

	it("stays blank until the initial sections have loaded", async ({
		expect,
	}) => {
		mainOnly()
		const wrapper = await mountHeader({ allInitialSectionsLoaded: false })

		expect(wrapper.findComponent(DocumentHeader).text()).toBe("")
	})

	it("shows the document breadcrumbs", async ({ expect }) => {
		mainOnly()
		const wrapper = await mountHeader()

		expect(wrapper.text()).toContain("Runbook")
	})

	it("omits the breadcrumbs while the document is still loading", async ({
		expect,
	}) => {
		mainOnly()
		const wrapper = await mountHeader({ breadcrumbs: null })

		expect(wrapper.text()).not.toContain("Runbook")
	})

	it("shows when the document was last edited", async ({ expect }) => {
		mainOnly()
		const wrapper = await mountHeader({
			timestamps: {
				[MAIN_BRANCH]: {
					updated: { at: "2026-03-14T12:00:00Z", user: { name: "Ada" } },
					created: { at: "2026-03-01T12:00:00Z", user: { name: "Ada" } },
				},
			},
		})

		expect(wrapper.text()).toContain("Edited Mar 14")
	})

	it("names an editor who is gone as a deleted user", async ({ expect }) => {
		vi.useFakeTimers()
		mainOnly()
		const wrapper = await mountHeader({
			timestamps: {
				[MAIN_BRANCH]: {
					updated: { at: "2026-03-14T12:00:00Z", user: null },
					created: { at: "2026-03-01T12:00:00Z", user: null },
				},
			},
		})
		const edited = wrapper
			.findAll("[data-slot='tooltip-trigger']")
			.find((trigger) => trigger.text().includes("Edited"))

		await edited?.trigger("pointermove")
		await vi.advanceTimersByTimeAsync(1000)

		const tooltip = document.getElementById(
			edited?.attributes("aria-describedby") ?? "",
		)
		expect(tooltip?.textContent).toContain(t("general.deleted-user"))
	})

	it("lists who viewed the branch under the timestamp", async ({ expect }) => {
		vi.useFakeTimers()
		mainOnly()
		views = [{ userId: "ada", viewedAt: "2026-03-15T12:00:00Z" }]
		seedAuthOrganization({
			members: [{ userId: "ada", user: { name: "Ada" } }],
		})
		const wrapper = await mountHeader({
			timestamps: {
				[MAIN_BRANCH]: {
					updated: { at: "2026-03-14T12:00:00Z", user: { name: "Ada" } },
					created: { at: "2026-03-01T12:00:00Z", user: { name: "Ada" } },
				},
			},
		})
		const edited = wrapper
			.findAll("[data-slot='tooltip-trigger']")
			.find((trigger) => trigger.text().includes("Edited"))

		await edited?.trigger("pointermove")
		await vi.advanceTimersByTimeAsync(1000)

		// the described-by node is a copy reka-ui takes when the tooltip
		// opens, before the viewers arrive. The visible body around it is
		// what updates
		const tooltip = document
			.getElementById(edited?.attributes("aria-describedby") ?? "")
			?.closest("[data-slot='tooltip-content']")
		// the viewers arrive through a request the tooltip gives no signal for
		await vi.waitFor(() => {
			expect(tooltip?.textContent).toContain("Mar 15")
		}, WAIT_FOR_OPTIONS)
		expect(tooltip?.textContent).toContain(
			t("editor.navbar.timestamp.viewed-by"),
		)
	})

	it("omits the timestamp when the branch has none", async ({ expect }) => {
		mainOnly()
		const wrapper = await mountHeader({ timestamps: {} })

		expect(wrapper.text()).not.toContain("Edited")
	})

	it("opens the activity timeline from the editor", async ({ expect }) => {
		mainOnly()
		const wrapper = await mountHeader()
		await activityTimelineToggle(wrapper).trigger("click")

		expect(useEditorStore().activityTimelineActive).toBe(true)
		expect(activityTimelineToggle(wrapper).attributes("aria-pressed")).toBe(
			"true",
		)
		expect(renderedIconNames(wrapper)).toContain("mingcute:history-line")
	})

	it("goes back to the editor from the activity timeline", async ({
		expect,
	}) => {
		mainOnly()
		useEditorStore().setActivityTimelineActive(true)
		const wrapper = await mountHeader()
		await activityTimelineToggle(wrapper).trigger("click")

		expect(useEditorStore().activityTimelineActive).toBe(false)
		expect(activityTimelineToggle(wrapper).attributes("aria-pressed")).toBe(
			"false",
		)
		expect(renderedIconNames(wrapper)).toContain("mingcute:pencil-line")
	})

	it("offers the activity timeline to a viewer of a protected branch", async ({
		expect,
	}) => {
		mainOnly()
		seedDocumentRole(DOC_ID, "viewer")
		useEditorStore().setActiveBranchProtected(true)
		const wrapper = await mountHeader()

		expect(activityTimelineToggle(wrapper).exists()).toBe(true)
	})

	it("switches from edit mode to read mode in the first row of the options menu", async ({
		expect,
	}) => {
		useEditorStore().updateMainAreaWidth(1400)
		mainOnly()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)
		const firstRow = at(menuItemTexts(), 0)

		menuItem(t("editor.navbar.document-options.mode.read-title")).click()
		await nextTick()

		expect(firstRow).toBe(t("editor.navbar.document-options.mode.read-title"))
		expect(useEditorMeta().isEditable.value).toBe(false)
	})

	it("switches from read mode back to edit mode from the options menu", async ({
		expect,
	}) => {
		mainOnly()
		useEditorMeta().setEditable(false)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(t("editor.navbar.document-options.mode.edit-title")).click()
		await nextTick()

		expect(useEditorMeta().isEditable.value).toBe(true)
	})

	it("offers no read mode while the branch is protected", async ({
		expect,
	}) => {
		mainOnly()
		useEditorStore().setActiveBranchProtected(true)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		expect(menuItemTexts()).not.toContain(
			t("editor.navbar.document-options.mode.read-title"),
		)
		expect(menuItemTexts()).not.toContain(
			t("editor.navbar.document-options.mode.edit-title"),
		)
	})

	it("offers a version picker once the document is reviewable", async ({
		expect,
	}) => {
		mainAndDraft()
		const wrapper = await mountHeader()

		expect(wrapper.text()).toContain(t("general.branch-labels.main"))
	})

	it("offers no branch picker while the draft branch is still being created", async ({
		expect,
	}) => {
		seedBranches([
			{ branchId: MAIN_BRANCH, branch: "main", default: true },
			{ branchId: UNSAVED_DRAFT_BRANCH, branch: "draft", default: false },
		])
		const wrapper = await mountHeader()

		expect(wrapper.text()).not.toContain(t("general.branch-labels.main"))
	})

	it("names the draft version when the draft branch is active", async ({
		expect,
	}) => {
		mainAndDraft()
		useEditorStore().activeBranchId = DRAFT_BRANCH
		const wrapper = await mountHeader()

		expect(wrapper.text()).toContain(t("general.branch-labels.draft"))
	})

	it("falls back to the main version when the active branch is unknown", async ({
		expect,
	}) => {
		mainAndDraft()
		useEditorStore().activeBranchId = "gone".padEnd(20, "0")
		const wrapper = await mountHeader()

		expect(wrapper.text()).toContain(t("general.branch-labels.main"))
	})

	it("switches to the draft branch from the version picker", async ({
		expect,
	}) => {
		mainAndDraft()
		const editorStore = useEditorStore()
		const wrapper = await mountHeader()
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

		menuItem(t("general.branch-labels.draft")).click()
		await nextTick()

		expect(editorStore.activeBranchId).toBe(DRAFT_BRANCH)
		expect(editorStore.targetBranchId).toBe(MAIN_BRANCH)
	})

	it.for([
		{
			role: "editor",
			expected: "editor.navbar.document-modes.draft.description",
		},
		{
			role: "viewer",
			expected: "editor.navbar.document-modes.draft.description-viewer",
		},
	] as const)(
		"describes the draft branch to a $role of the document",
		async ({ role, expected }, { expect }) => {
			mainAndDraft()
			seedDocumentRole(DOC_ID, role)
			const wrapper = await mountHeader()
			await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

			expect(menuItem(t("general.branch-labels.draft")).textContent).toContain(
				t(expected),
			)
		},
	)

	it("switches back to the main branch from the version picker", async ({
		expect,
	}) => {
		mainAndDraft()
		const editorStore = useEditorStore()
		editorStore.activeBranchId = DRAFT_BRANCH
		const wrapper = await mountHeader()
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

		menuItem(t("general.branch-labels.main")).click()
		await nextTick()

		expect(editorStore.activeBranchId).toBe(MAIN_BRANCH)
		expect(editorStore.targetBranchId).toBeNull()
	})

	it("hides the view toggle while the main area is no wider than the compact column", async ({
		expect,
	}) => {
		mainOnly()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		expect(menuItemTexts()).not.toContain(
			t("editor.navbar.document-options.view.full-title"),
		)
		expect(menuItemTexts()).not.toContain(
			t("editor.navbar.document-options.view.compact-title"),
		)
	})

	it("offers the full view once the main area is wider than the compact column", async ({
		expect,
	}) => {
		useEditorStore().updateMainAreaWidth(1400)
		mainOnly()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		expect(menuItemTexts()).toContain(
			t("editor.navbar.document-options.view.full-title"),
		)
	})

	it("switches to the full view from the options menu", async ({ expect }) => {
		useEditorStore().updateMainAreaWidth(1400)
		mainOnly()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(t("editor.navbar.document-options.view.full-title")).click()
		await nextTick()

		expect(useEditorMeta().isCompactView.value).toBe(false)
	})

	it("offers the compact view while the full view is active", async ({
		expect,
	}) => {
		useEditorStore().updateMainAreaWidth(1400)
		mainOnly()
		useEditorMeta().toggleCompactView()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		expect(menuItemTexts()).toContain(
			t("editor.navbar.document-options.view.compact-title"),
		)
	})

	it("asks to duplicate the document from the options menu", async ({
		expect,
	}) => {
		mainOnly()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(t("editor.navbar.document-options.duplicate.title")).click()
		await nextTick()

		expect(
			wrapper.findComponent(DocumentHeader).emitted("duplicate-document"),
		).toHaveLength(1)
	})

	it("asks to delete the document from the options menu", async ({
		expect,
	}) => {
		mainOnly()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(t("editor.navbar.document-options.delete.title")).click()
		await nextTick()

		expect(
			wrapper.findComponent(DocumentHeader).emitted("delete-document"),
		).toHaveLength(1)
	})

	it("opens the review workflow by branching off main and protecting it", async ({
		expect,
	}) => {
		mainOnly()
		const created = mockEndpoint(
			"POST",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches`,
			() => ({ branchId: DRAFT_BRANCH }),
		)
		const updated = mockEndpoint(
			"PUT",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches/${MAIN_BRANCH}`,
			() => ({}),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(
			t("editor.navbar.document-options.review-workflow.enable-title"),
		).click()
		await settleMutations()

		expect(created).toHaveLength(1)
		expect(created[0]?.body).toEqual({
			branch: "draft",
			sourceBranchId: MAIN_BRANCH,
		})
		expect(updated[0]?.body).toEqual({ protected: true })
	})

	it("asks for confirmation before dropping every draft and unprotecting main", async ({
		expect,
	}) => {
		vi.useFakeTimers()
		mainAndDraft()
		const deleted = mockEndpoint(
			"DELETE",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches/${DRAFT_BRANCH}`,
			() => ({}),
		)
		const updated = mockEndpoint(
			"PUT",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches/${MAIN_BRANCH}`,
			() => ({}),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(
			t("editor.navbar.document-options.review-workflow.disable-title"),
		).click()
		await nextTick()

		expect(deleted).toHaveLength(0)

		teleportedButton(
			t(
				"editor.navbar.document-options.review-workflow.disable-confirm-modal.confirm-button",
			),
		).click()
		await vi.advanceTimersByTimeAsync(300)
		await settleMutations()

		expect(deleted).toHaveLength(1)
		expect(updated[0]?.body).toEqual({ protected: false })
	})

	it("keeps review off when a teammate turned it off before the confirmation", async ({
		expect,
	}) => {
		vi.useFakeTimers()
		mainAndDraft()
		const created = mockEndpoint(
			"POST",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches`,
			() => ({ branchId: DRAFT_BRANCH }),
		)
		const updated = mockEndpoint(
			"PUT",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches/${MAIN_BRANCH}`,
			() => ({}),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)
		menuItem(
			t("editor.navbar.document-options.review-workflow.disable-title"),
		).click()
		await nextTick()
		mainOnly()

		teleportedButton(
			t(
				"editor.navbar.document-options.review-workflow.disable-confirm-modal.confirm-button",
			),
		).click()
		await vi.advanceTimersByTimeAsync(300)
		await settleMutations()

		expect(created).toHaveLength(0)
		expect(updated.map((call) => call.body)).toEqual([{ protected: false }])
	})

	it("closes the confirmation when another page opens", async ({ expect }) => {
		mainAndDraft()
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)
		menuItem(
			t("editor.navbar.document-options.review-workflow.disable-title"),
		).click()
		await nextTick()
		const modal = wrapper.findComponent({ name: "DisableReviewabilityModal" })
		expect(modal.props("modelValue")).not.toBeNull()

		useEditorStore().activeDocumentId = "doc2".padEnd(20, "0")
		await nextTick()

		expect(modal.props("modelValue")).toBeNull()
	})

	it("leaves every branch alone when the confirmation is cancelled", async ({
		expect,
	}) => {
		mainAndDraft()
		const deleted = mockEndpoint(
			"DELETE",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches/${DRAFT_BRANCH}`,
			() => ({}),
		)
		const updated = mockEndpoint(
			"PUT",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches/${MAIN_BRANCH}`,
			() => ({}),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(
			t("editor.navbar.document-options.review-workflow.disable-title"),
		).click()
		await nextTick()

		teleportedButton(
			t(
				"editor.navbar.document-options.review-workflow.disable-confirm-modal.cancel-button",
			),
		).click()
		await nextTick()

		expect.soft(deleted).toHaveLength(0)
		expect.soft(updated).toHaveLength(0)
	})

	it("warns when the reviewability change fails", async ({ expect }) => {
		mainOnly()
		mockEndpoint(
			"POST",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches`,
			() => {
				throw createError({ status: 500 })
			},
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(
			t("editor.navbar.document-options.review-workflow.enable-title"),
		).click()
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
	})

	it("shows only the access denied toast for a refused reviewability change", async ({
		expect,
	}) => {
		mainOnly()
		mockEndpoint(
			"POST",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches`,
			(_call, event) => refuseForRole(event),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(
			t("editor.navbar.document-options.review-workflow.enable-title"),
		).click()
		await settleMutations()

		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("general.errors.role-not-allowed") },
		])
	})

	it("leaves the branches alone when no document is active", async ({
		expect,
	}) => {
		mainOnly()
		const created = mockEndpoint(
			"POST",
			`http://test.local/auth-realtime/api/documents/${DOC_ID}/branches`,
			() => ({ branchId: DRAFT_BRANCH }),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)
		useEditorStore().activeDocumentId = null

		menuItem(
			t("editor.navbar.document-options.review-workflow.enable-title"),
		).click()
		await settleMutations()

		expect(created).toHaveLength(0)
	})

	it("hides the assistant button and its separator on a deployment without the assistant", async ({
		expect,
	}) => {
		mainOnly()
		seedCapabilities({ aiAssistant: { status: AssistantStatus.Inactive } })
		const wrapper = await mountHeader()

		expect(wrapper.text()).not.toContain(t("editor.navbar.open-ai-assistant"))
		expect(wrapper.findAll(ASSISTANT_SEPARATOR_SELECTOR)).toHaveLength(0)
	})

	it("offers the assistant button behind a separator when the assistant runs", async ({
		expect,
	}) => {
		mainOnly()
		seedCapabilities({
			aiAssistant: { status: AssistantStatus.ActiveButWeak, model: "small" },
		})
		const wrapper = await mountHeader()

		expect(wrapper.text()).toContain(t("editor.navbar.open-ai-assistant"))
		expect(wrapper.findAll(ASSISTANT_SEPARATOR_SELECTOR)).toHaveLength(1)
	})

	it("publishes the header height so the page can offset content", async ({
		expect,
	}) => {
		mainOnly()
		await mountHeader()

		expect(
			document.documentElement.style.getPropertyValue(
				"--document-header-height",
			),
		).toBe("0px")
	})

	it("opens the document access as a submenu of the options on a wide screen", async ({
		expect,
	}) => {
		stubViewportMatches(true)
		mainOnly()
		const rules = mockEndpoint(
			"GET",
			`/api/documents/${DOC_ID}/access/rules`,
			() => accessRules(),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		await openSubMenu(t("editor.navbar.document-options.access.title"))
		await settleMutations()

		expect
			.soft(
				document.body.querySelector("[data-slot='dropdown-menu-sub-content']")
					?.textContent,
			)
			.toContain(t("access.page.description"))
		expect
			.soft(document.body.querySelector("[data-slot='sheet-content']"))
			.toBeNull()
		expect.soft(rules).toHaveLength(1)
	})

	it("opens the document access as a sheet on a narrow screen", async ({
		expect,
	}) => {
		stubViewportMatches(false)
		mainOnly()
		mockEndpoint("GET", `/api/documents/${DOC_ID}/access/rules`, () =>
			accessRules(),
		)
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		menuItem(t("editor.navbar.document-options.access.title")).click()
		await settleMutations()

		expect
			.soft(
				document.body.querySelector("[data-slot='sheet-content']")?.textContent,
			)
			.toContain(t("access.page.description"))
		expect
			.soft(
				document.body.querySelector("[data-slot='dropdown-menu-sub-content']"),
			)
			.toBeNull()
	})

	it("offers a document viewer only the access and a copy", async ({
		expect,
	}) => {
		mainOnly()
		seedTree("editor", "viewer")
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		expect(menuItemTexts()).toEqual([
			t("editor.navbar.document-options.access.title"),
			t("editor.navbar.document-options.duplicate.title"),
		])
	})

	it("offers no copy when the reader cannot edit the parent", async ({
		expect,
	}) => {
		mainOnly()
		seedTree("viewer", "editor")
		const wrapper = await mountHeader()
		await openOptionsMenu(wrapper)

		expect(menuItemTexts()).not.toContain(
			t("editor.navbar.document-options.duplicate.title"),
		)
	})
})

function accessRules(): DocumentAccessRules {
	return {
		sourceDocumentId: DOC_ID,
		inherited: false,
		everyone: "editor",
		grants: [],
		canManage: true,
	}
}

// the open document sits below a parent, each with the reader's role on it
function seedTree(parentRole: DocumentRole, role: DocumentRole) {
	seedQueryData(
		["documents", "tree"],
		[
			{
				id: "parent".padEnd(20, "0"),
				documentName: "Handbook",
				icon: "lucide:file",
				protected: false,
				role: parentRole,
				children: [
					{
						id: DOC_ID,
						documentName: "Runbook",
						icon: "lucide:file",
						protected: false,
						role: role,
					},
				],
			},
		],
	)
}
