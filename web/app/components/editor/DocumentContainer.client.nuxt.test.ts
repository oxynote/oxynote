import { mockNuxtImport, mountSuspended } from "@nuxt/test-utils/runtime"
import type { onAuthenticatedParameters } from "@hocuspocus/provider"
import { enableAutoUnmount, type VueWrapper } from "@vue/test-utils"
import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import DocumentContainer from "./DocumentContainer.client.vue"
import {
	clearQueryCache,
	disposeMockEndpoints,
	makeXid,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import {
	at,
	emitFrom,
	mockAuthEndpoint,
	seedAuthOrganization,
	seedAuthSession,
	seedPersistentState,
	settleMutations,
	t,
	WAIT_FOR_OPTIONS,
} from "~/components/test-helpers"
import { stubThemeColorContext } from "./test-helpers/theme"
import { MERMAID_BLOCK_NAME } from "./blocks/node-names"
import { EDITOR_SCHEMA_VERSION } from "@oxynote/common/schema-version"
import type WsState from "~/utils/websocket"
import { makeWsHooksChangeTopic } from "~/utils"

// the real provider opens a websocket to the realtime service; the
// stand-in records what it was asked to sync and lets the suite fire the
// callbacks the container passes it
interface ProviderOptions {
	name: string
	websocketProvider: { url: string }
	sessionAwareness: boolean
	onSynced: () => void
	onConnect: () => void
	onAuthenticationFailed: () => void
	onAuthenticated: (data: onAuthenticatedParameters) => void
	onStateless: (message: { payload: string }) => void
}

interface ProviderEntry {
	name: string
	options: ProviderOptions
	attach: () => void
	attached: boolean
	destroy: () => void
	destroyed: boolean
}

const providers = vi.hoisted(() => {
	return {
		created: [] as ProviderEntry[],
	}
})

const { showToastMessageMock } = vi.hoisted(() => {
	return { showToastMessageMock: vi.fn() }
})

vi.mock("~/components/toast", () => {
	return { showToastMessage: showToastMessageMock }
})

vi.mock("@hocuspocus/provider", () => {
	function FakeProvider(options: ProviderOptions): ProviderEntry {
		const entry: ProviderEntry = {
			name: options.name,
			options: options,
			attach: () => {
				entry.attached = true
			},
			attached: false,
			destroy: () => {
				entry.destroyed = true
			},
			destroyed: false,
		}

		providers.created.push(entry)

		return entry
	}

	function FakeSocket(options: { url: string }) {
		return {
			url: options.url,
			configuration: { providerMap: new Map() },
			destroy: () => undefined,
		}
	}

	return {
		HocuspocusProvider: FakeProvider,
		HocuspocusProviderWebsocket: FakeSocket,
	}
})

const redirectToLogin = vi.hoisted(() => vi.fn())
const reloadPage = vi.hoisted(() => vi.fn())

mockNuxtImport("reloadNuxtApp", () => reloadPage)

vi.mock("~/plugins/03.api-fetch", async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	redirectToLogin: redirectToLogin,
}))

const DOCUMENT_ID = makeXid("doc")
const BRANCH_ID = makeXid("brancha")
const TARGET_BRANCH_ID = makeXid("branchb")
const USER_ID = makeXid("usme")

// the three editors each drive a live tiptap instance of their own; the
// container's contract with them is which of them it shows and what it
// does with the editors they hand back
const editorStubs = {
	NameEditor: true,
	ContentEditor: true,
	DiffEditor: true,
}

function seedBranches(...branches: { branchId: string; protected: boolean }[]) {
	seedQueryData(["documents", DOCUMENT_ID, "branches"], branches)
}

function mountContainer(props: Record<string, unknown> = {}) {
	return mountSuspended(DocumentContainer, {
		props: { allInitialSectionsLoaded: true, timestamps: {}, ...props },
		global: { stubs: editorStubs },
	})
}

function providerFor(branchId: string) {
	const entry = providers.created.find(
		(candidate) => candidate.name === `${DOCUMENT_ID}-${branchId}`,
	)
	if (!entry) {
		throw new Error(`no provider was created for branch ${branchId}`)
	}

	return entry
}

async function sync(branchId: string) {
	providerFor(branchId).options.onSynced()
	await nextTick()
}

// the read-only warning waits five seconds for the connection to come back.
async function passWarningDelay() {
	await vi.advanceTimersByTimeAsync(5_000)
}

function contentPane(wrapper: VueWrapper) {
	return wrapper.get("div:has(> content-editor-stub)")
}

function activityTimelineShown(wrapper: VueWrapper): boolean {
	return activityTimelineElem(wrapper).style.display !== "none"
}

function activityTimelineElem(wrapper: VueWrapper): HTMLElement {
	return wrapper.get<HTMLElement>(
		`section[aria-label="${t("editor.activity-timeline.title")}"]`,
	).element
}

function bodyShown(wrapper: VueWrapper): boolean {
	return wrapper.findComponent({ name: "NameEditor" }).exists()
}

// the wrapper the container fades in; it stays in layout at opacity 0
// until the content is ready and the other sections have loaded
function bodyVisible(wrapper: VueWrapper): boolean {
	return wrapper
		.find(".editor-scroll-highlight-container")
		.classes("opacity-100")
}

function bodyInteractive(wrapper: VueWrapper): boolean {
	return !wrapper
		.find(".editor-scroll-highlight-container")
		.classes("pointer-events-none")
}

// what ContentEditor hands over: the container reads the asynchronously
// rendered blocks of the document it holds, the rest is the chain it kicks
// after diffs
function fakeEditor(mermaidUids: string[] = []) {
	return {
		chain: () => ({ run: () => true }),
		commands: { refreshGapDecorations: vi.fn() },
		setEditable: vi.fn(),
		state: {
			doc: {
				descendants: (visit: (node: object) => void) => {
					mermaidUids.forEach((uid) => {
						visit({ type: { name: MERMAID_BLOCK_NAME }, attrs: { uid } })
					})
				},
			},
		},
	}
}

async function readyEditor(wrapper: VueWrapper, mermaidUids: string[] = []) {
	emitFrom(wrapper, "ContentEditor", "editor-ready", fakeEditor(mermaidUids))
	await nextTick()
}

// the test environment builds a PageTransitionEvent without honouring the
// persisted flag, so it is defined on the event directly.
function pagehide(persisted: boolean): Event {
	const event = new Event("pagehide")

	Object.defineProperty(event, "persisted", { value: persisted })

	return event
}

// the editor store, the auth and query caches and the recorded providers
// are all shared, so these tests cannot interleave
describe("<DocumentContainer>", { concurrent: false }, () => {
	// a container keeps syncing its branches for as long as it is mounted,
	// so a leftover one would answer for the next test too
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] })
		stubThemeColorContext()
		providers.created.splice(0)
		redirectToLogin.mockReset()
		reloadPage.mockReset()
		showToastMessageMock.mockReset()
		clearQueryCache()
		useEditorMeta().setEditable(true)
		seedPersistentState("editor-compact-view", true)
		useEditorStore().updateMainAreaWidth(1400)
		useEditorStore().updateActiveDocumentId(DOCUMENT_ID)
		useEditorStore().updateActiveBranchId(BRANCH_ID)
		useEditorStore().updateTargetBranchId(null)
		useEditorStore().updatePreloadedBranchIds([])
		useEditorStore().setReviewableDiffActive(false)
		useEditorStore().setActivityTimelineActive(false)
		seedAuthSession({ id: USER_ID, name: "Me" })
		seedBranches({ branchId: BRANCH_ID, protected: false })
		seedQueryData(["documents", "hooks", DOCUMENT_ID, BRANCH_ID], [])
		mockEndpoint("GET", "/api/documents/tree", () => [])
	})

	afterEach(() => {
		vi.useRealTimers()
	})
	afterEach(disposeMockEndpoints)
	afterEach(() => {
		useWebSocketStateStore().state = null
	})

	// stubSocket stands in for the socket, handing back every handler a
	// mount subscribes so a test can fire the server's message itself
	function stubSocket() {
		const handlers: ((payload: object) => void)[] = []
		const subscribe = vi.fn(
			(_topic: string, handler: (payload: object) => void) => {
				handlers.push(handler)

				return () => undefined
			},
		)
		useWebSocketStateStore().state = {
			subscribe: subscribe,
		} as unknown as WsState

		return { handlers, subscribe }
	}

	it("shows the activity timeline in place of the content", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		useEditorStore().setActivityTimelineActive(true)
		await nextTick()

		expect(activityTimelineShown(wrapper)).toBe(true)
		expect(contentPane(wrapper).classes()).toContain("invisible")
		expect(bodyShown(wrapper)).toBe(true)
	})

	it("brings the content back when the activity timeline closes", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		useEditorStore().setActivityTimelineActive(true)
		await nextTick()
		useEditorStore().setActivityTimelineActive(false)
		await nextTick()

		expect(activityTimelineShown(wrapper)).toBe(false)
		expect(contentPane(wrapper).classes()).not.toContain("invisible")
	})

	it("keeps the activity timeline mounted while it is closed", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		const timelineElem = activityTimelineElem(wrapper)
		useEditorStore().setActivityTimelineActive(true)
		await nextTick()
		useEditorStore().setActivityTimelineActive(false)
		await nextTick()

		expect(activityTimelineElem(wrapper)).toBe(timelineElem)
	})

	it("keeps the activity timeline mounted across a switch to a synced branch", async ({
		expect,
	}) => {
		seedBranches(
			{ branchId: BRANCH_ID, protected: false },
			{ branchId: TARGET_BRANCH_ID, protected: false },
		)
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		await sync(TARGET_BRANCH_ID)
		const timelineElem = activityTimelineElem(wrapper)
		const contentElem = contentPane(wrapper).element
		useEditorStore().updateActiveBranchId(TARGET_BRANCH_ID)
		await nextTick()

		expect(activityTimelineElem(wrapper)).toBe(timelineElem)
		expect(contentPane(wrapper).element).not.toBe(contentElem)
	})

	it("keeps the activity timeline mounted while the new branch loads", async ({
		expect,
	}) => {
		useEditorStore().setActivityTimelineActive(true)
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		const timelineElem = activityTimelineElem(wrapper)
		useEditorStore().updateActiveBranchId(TARGET_BRANCH_ID)
		await nextTick()

		expect(activityTimelineElem(wrapper)).toBe(timelineElem)
		expect(activityTimelineShown(wrapper)).toBe(true)
		expect(bodyShown(wrapper)).toBe(false)
	})

	it("refetches the branch's hooks when the server says they changed", async ({
		expect,
	}) => {
		const calls = mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/hooks`,
			() => [],
		)
		const { handlers, subscribe } = stubSocket()
		await mountContainer()

		// the list was seeded, so nothing has been fetched yet
		const before = calls.length
		handlers.forEach((handler) => {
			handler({ branchId: BRANCH_ID })
		})
		await vi.waitFor(() => {
			expect(calls.length).toBeGreaterThan(before)
		}, WAIT_FOR_OPTIONS)
		expect(subscribe).toHaveBeenCalledTimes(1)
		expect(subscribe.mock.calls[0]?.[0]).toBe(
			makeWsHooksChangeTopic(DOCUMENT_ID),
		)
	})

	it("leaves the hooks alone when another branch's hooks changed", async ({
		expect,
	}) => {
		const calls = mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/hooks`,
			() => [],
		)
		const { handlers } = stubSocket()
		await mountContainer()

		const before = calls.length
		handlers.forEach((handler) => {
			handler({ branchId: TARGET_BRANCH_ID })
		})
		await settleMutations()

		expect(calls.length).toBe(before)
	})

	it("loads the target's hooks before the diff is turned on", async ({
		expect,
	}) => {
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		const calls = mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/hooks`,
			() => [],
		)

		await mountContainer()

		// the query fires from a watcher once the container has mounted
		await vi.waitFor(() => {
			expect(calls.map((call) => call.query.branchId)).toEqual([
				TARGET_BRANCH_ID,
			])
		}, WAIT_FOR_OPTIONS)
	})

	it("refetches the target's hooks when the server says they changed", async ({
		expect,
	}) => {
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		seedQueryData(["documents", "hooks", DOCUMENT_ID, TARGET_BRANCH_ID], [])
		const calls = mockEndpoint(
			"GET",
			`/api/documents/${DOCUMENT_ID}/hooks`,
			() => [],
		)
		const { handlers } = stubSocket()
		await mountContainer()

		handlers.forEach((handler) => {
			handler({ branchId: TARGET_BRANCH_ID })
		})

		await vi.waitFor(() => {
			expect(calls.map((call) => call.query.branchId)).toEqual([
				TARGET_BRANCH_ID,
			])
		}, WAIT_FOR_OPTIONS)
	})

	it("subscribes to no hooks topic while no page is open", async ({
		expect,
	}) => {
		useEditorStore().updateActiveDocumentId(null)
		const { subscribe } = stubSocket()
		await mountContainer()

		expect(subscribe).toHaveBeenCalledTimes(0)
	})

	it("syncs the active branch under the document and branch id", async ({
		expect,
	}) => {
		await mountContainer()

		expect(providers.created.map((entry) => entry.name)).toEqual([
			`${DOCUMENT_ID}-${BRANCH_ID}`,
		])
	})

	it("tells the realtime service which editor schema it speaks", async ({
		expect,
	}) => {
		await mountContainer()

		expect(providerFor(BRANCH_ID).options.websocketProvider.url).toBe(
			`${useRuntimeConfig().public.authRealtimeAPIBaseWsURL}?schemaVersion=${EDITOR_SCHEMA_VERSION}`,
		)
	})

	it("joins the shared socket with every branch it syncs", async ({
		expect,
	}) => {
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		await mountContainer()

		const target = providerFor(TARGET_BRANCH_ID)
		expect(providerFor(BRANCH_ID).options.websocketProvider).toBe(
			target.options.websocketProvider,
		)
		expect(providers.created.map((entry) => entry.attached)).toEqual([
			true,
			true,
		])
	})

	it("syncs each branch under a session of its own", async ({ expect }) => {
		await mountContainer()

		expect(providerFor(BRANCH_ID).options.sessionAwareness).toBe(true)
	})

	it("keeps the socket for the next page it opens", async ({ expect }) => {
		const wrapper = await mountContainer()
		const socket = providerFor(BRANCH_ID).options.websocketProvider
		wrapper.unmount()
		providers.created.splice(0)
		await mountContainer()

		expect(providerFor(BRANCH_ID).options.websocketProvider).toBe(socket)
	})

	it("releases the socket when it closes", async ({ expect }) => {
		const wrapper = await mountContainer()
		const release = vi.spyOn(useRealtimeSocketStore(), "release")
		wrapper.unmount()

		expect(release).toHaveBeenCalledOnce()
	})

	it("syncs the preloaded branches too", async ({ expect }) => {
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		await mountContainer()

		expect(providers.created.map((entry) => entry.name)).toContain(
			`${DOCUMENT_ID}-${TARGET_BRANCH_ID}`,
		)
	})

	it("stops syncing a branch once it leaves the list", async ({ expect }) => {
		useEditorStore().updatePreloadedBranchIds([BRANCH_ID, TARGET_BRANCH_ID])
		await mountContainer()

		useEditorStore().updatePreloadedBranchIds([BRANCH_ID])
		await nextTick()

		expect(
			providers.created.map((entry) => [entry.name, entry.destroyed]),
		).toEqual([
			[`${DOCUMENT_ID}-${BRANCH_ID}`, false],
			[`${DOCUMENT_ID}-${TARGET_BRANCH_ID}`, true],
		])
	})

	it("keeps syncing the open branches while the list misses them", async ({
		expect,
	}) => {
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		useEditorStore().updatePreloadedBranchIds([BRANCH_ID, TARGET_BRANCH_ID])
		await mountContainer()

		useEditorStore().updatePreloadedBranchIds([])
		await nextTick()

		expect(providers.created.map((entry) => entry.destroyed)).toEqual([
			false,
			false,
		])
	})

	it("syncs no preloaded branch the server is still creating", async ({
		expect,
	}) => {
		useEditorStore().updatePreloadedBranchIds([
			TARGET_BRANCH_ID,
			"DpDX-i1IHEFTlJSxdTPRq",
		])
		await mountContainer()

		expect(providers.created.map((entry) => entry.name)).toEqual([
			`${DOCUMENT_ID}-${TARGET_BRANCH_ID}`,
			`${DOCUMENT_ID}-${BRANCH_ID}`,
		])
	})

	it("syncs the branch a diff compares against", async ({ expect }) => {
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		await mountContainer()

		expect(providers.created.map((entry) => entry.name)).toContain(
			`${DOCUMENT_ID}-${TARGET_BRANCH_ID}`,
		)
	})

	it("syncs each branch only once", async ({ expect }) => {
		useEditorStore().updatePreloadedBranchIds([BRANCH_ID])
		useEditorStore().updateTargetBranchId(BRANCH_ID)
		await mountContainer()

		expect(providers.created).toHaveLength(1)
	})

	it("syncs nothing while no page is open", async ({ expect }) => {
		useEditorStore().updateActiveDocumentId(null)
		await mountContainer()

		expect(providers.created).toHaveLength(0)
	})

	it("stays empty until the active branch has synced", async ({ expect }) => {
		const wrapper = await mountContainer()

		expect(bodyShown(wrapper)).toBe(false)
	})

	it("shows the editors once the active branch has synced", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		expect(bodyShown(wrapper)).toBe(true)
		expect(wrapper.findComponent({ name: "ContentEditor" }).exists()).toBe(true)
	})

	it("keeps the editors hidden until the sidebar has finished loading", async ({
		expect,
	}) => {
		const wrapper = await mountContainer({ allInitialSectionsLoaded: false })

		await sync(BRANCH_ID)
		await readyEditor(wrapper)

		expect(bodyShown(wrapper)).toBe(true)
		expect(bodyVisible(wrapper)).toBe(false)
	})

	it("keeps the editors hidden until the content editor is ready", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		expect(bodyShown(wrapper)).toBe(true)
		expect(bodyVisible(wrapper)).toBe(false)
		expect(bodyInteractive(wrapper)).toBe(false)
		expect(wrapper.emitted("initial-load-complete")).toBeUndefined()
	})

	it("reports the initial load once the first editor is ready", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		await readyEditor(wrapper)

		expect(wrapper.emitted("initial-load-complete")).toHaveLength(1)
		expect(bodyVisible(wrapper)).toBe(true)
		expect(bodyInteractive(wrapper)).toBe(true)
	})

	it("holds the initial load until every asynchronous block has rendered", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		await readyEditor(wrapper, ["diagram-a", "diagram-b"])
		useEditorStore().markBlockRenderSettled("diagram-a")
		await nextTick()
		expect(wrapper.emitted("initial-load-complete")).toBeUndefined()

		useEditorStore().markBlockRenderSettled("diagram-b")
		await nextTick()

		expect(wrapper.emitted("initial-load-complete")).toHaveLength(1)
		expect(bodyVisible(wrapper)).toBe(true)
	})

	it("reports the initial load once even when a later editor arrives", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		await readyEditor(wrapper)
		await readyEditor(wrapper, ["diagram-late"])

		expect(wrapper.emitted("initial-load-complete")).toHaveLength(1)
	})

	it("treats a preloaded branch's sync as no initial load", async ({
		expect,
	}) => {
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		const wrapper = await mountContainer()
		await sync(TARGET_BRANCH_ID)

		expect(bodyShown(wrapper)).toBe(false)
		expect(wrapper.emitted("initial-load-complete")).toBeUndefined()
	})

	it("reports the fade-in once its transition ends", async ({ expect }) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		await readyEditor(wrapper)
		await wrapper
			.find(".editor-scroll-highlight-container")
			.trigger("transitionend")

		expect(wrapper.emitted("fade-in-complete")).toHaveLength(1)
	})

	// the session the suite seeds is the cached one, so each of these
	// answers the read that a refusal starts
	const NEW_SESSION = {
		session: { id: "session-2" },
		user: { id: USER_ID, name: "Me" },
	}

	it("sends the reader to the login page when the sync is refused and the session is gone", async ({
		expect,
	}) => {
		const reads = mockAuthEndpoint("get-session", () => null, "GET")
		await mountContainer()
		const reconnect = vi.spyOn(useRealtimeSocketStore(), "reconnect")
		providerFor(BRANCH_ID).options.onAuthenticationFailed()
		await settleMutations()

		expect(reads).toHaveLength(1)
		expect(redirectToLogin).toHaveBeenCalledTimes(1)
		expect(reconnect).not.toHaveBeenCalled()
	})

	it("reconnects when the sync is refused and the session is still valid", async ({
		expect,
	}) => {
		const reads = mockAuthEndpoint("get-session", () => NEW_SESSION, "GET")
		await mountContainer()
		const reconnect = vi.spyOn(useRealtimeSocketStore(), "reconnect")
		providerFor(BRANCH_ID).options.onAuthenticationFailed()
		await settleMutations()

		expect(reads).toHaveLength(1)
		expect(reconnect).toHaveBeenCalledExactlyOnceWith("session-2")
		expect(redirectToLogin).not.toHaveBeenCalled()
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	// a failed read does not say the session is gone, so the reader stays
	it("reconnects when the session cannot be read", async ({ expect }) => {
		mockAuthEndpoint(
			"get-session",
			(_call, event) => {
				setResponseStatus(event, 500)

				return { code: "BOOM", message: "boom" }
			},
			"GET",
		)
		await mountContainer()
		const reconnect = vi.spyOn(useRealtimeSocketStore(), "reconnect")
		providerFor(BRANCH_ID).options.onAuthenticationFailed()
		await settleMutations()

		expect(reconnect).toHaveBeenCalledExactlyOnceWith("")
		expect(redirectToLogin).not.toHaveBeenCalled()
	})

	it("reads the session once for the documents refused together", async ({
		expect,
	}) => {
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		const reads = mockAuthEndpoint("get-session", () => null, "GET")
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticationFailed()
		providerFor(TARGET_BRANCH_ID).options.onAuthenticationFailed()
		await settleMutations()

		expect(reads).toHaveLength(1)
		expect(redirectToLogin).toHaveBeenCalledTimes(2)
	})

	it("offers a page reload once the reconnects keep being refused", async ({
		expect,
	}) => {
		mockAuthEndpoint("get-session", () => NEW_SESSION, "GET")
		await mountContainer()
		const reconnect = vi.spyOn(useRealtimeSocketStore(), "reconnect")
		const { onAuthenticationFailed } = providerFor(BRANCH_ID).options
		onAuthenticationFailed()
		await settleMutations()
		onAuthenticationFailed()
		await settleMutations()
		onAuthenticationFailed()
		await settleMutations()
		expect(showToastMessageMock).not.toHaveBeenCalled()

		onAuthenticationFailed()
		await settleMutations()

		expect(reconnect).toHaveBeenCalledTimes(3)
		expect(redirectToLogin).not.toHaveBeenCalled()
		expect(showToastMessageMock).toHaveBeenCalledExactlyOnceWith(
			"error",
			t("editor.realtime-error.title"),
			t("editor.realtime-error.description"),
			{
				label: t("editor.reload-page"),
				onClick: expect.any(Function) as () => void,
			},
		)
		const action = showToastMessageMock.mock.calls[0]?.[3] as {
			onClick: () => void
		}
		action.onClick()
		expect(reloadPage).toHaveBeenCalledExactlyOnceWith({ force: true })
	})

	it("counts the refused reconnects anew once the sync is let in", async ({
		expect,
	}) => {
		mockAuthEndpoint("get-session", () => NEW_SESSION, "GET")
		await mountContainer()
		const reconnect = vi.spyOn(useRealtimeSocketStore(), "reconnect")
		const { onSynced, onAuthenticationFailed } = providerFor(BRANCH_ID).options
		onAuthenticationFailed()
		await settleMutations()
		onAuthenticationFailed()
		await settleMutations()
		onAuthenticationFailed()
		await settleMutations()
		onSynced()

		onAuthenticationFailed()
		await settleMutations()

		expect(reconnect).toHaveBeenCalledTimes(4)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	// the service authenticates a document before it loads it, so a
	// document it cannot load is let in and then refused on every
	// reconnect.
	it("offers a page reload when every reconnect is let in and then refused", async ({
		expect,
	}) => {
		mockAuthEndpoint("get-session", () => NEW_SESSION, "GET")
		await mountContainer()
		const reconnect = vi.spyOn(useRealtimeSocketStore(), "reconnect")
		const { onAuthenticated, onAuthenticationFailed } =
			providerFor(BRANCH_ID).options
		for (let attempt = 0; attempt < 4; attempt++) {
			onAuthenticated({ scope: "read-write" })
			onAuthenticationFailed()
			await settleMutations()
		}

		expect(reconnect).toHaveBeenCalledTimes(3)
		expect(showToastMessageMock).toHaveBeenCalledExactlyOnceWith(
			"error",
			t("editor.realtime-error.title"),
			t("editor.realtime-error.description"),
			{
				label: t("editor.reload-page"),
				onClick: expect.any(Function) as () => void,
			},
		)
	})

	it("leaves a refusal alone once the page has closed", async ({ expect }) => {
		mockAuthEndpoint("get-session", () => null, "GET")
		const wrapper = await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticationFailed()
		wrapper.unmount()
		await settleMutations()

		expect(redirectToLogin).not.toHaveBeenCalled()
	})

	it("tells the reader about an error the realtime service sends", async ({
		expect,
	}) => {
		const consoleError = vi.spyOn(console, "error").mockImplementation(() => {
			return undefined
		})
		showToastMessageMock.mockClear()
		await mountContainer()
		providerFor(BRANCH_ID).options.onStateless({
			payload: JSON.stringify({ type: "error" }),
		})

		expect(consoleError).toHaveBeenCalledTimes(1)
		expect(showToastMessageMock).toHaveBeenCalledTimes(1)
		expect(showToastMessageMock.mock.calls[0]?.[0]).toBe("error")
		const action = showToastMessageMock.mock.calls[0]?.[3] as {
			label: string
			onClick: () => void
		}
		expect(action.label).toBe(t("editor.reload-page"))
		expect(reloadPage).not.toHaveBeenCalled()
		action.onClick()
		expect(reloadPage).toHaveBeenCalledExactlyOnceWith({ force: true })
	})

	it("offers a page reload when the server makes an unprotected branch read-only", async ({
		expect,
	}) => {
		await mountContainer()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).toHaveBeenCalledExactlyOnceWith(
			"warning",
			t("editor.readonly-error.title"),
			t("editor.readonly-error.description"),
			{
				label: t("editor.reload-page"),
				onClick: expect.any(Function) as () => void,
			},
		)
		const action = showToastMessageMock.mock.calls[0]?.[3] as {
			onClick: () => void
		}
		expect(reloadPage).not.toHaveBeenCalled()
		action.onClick()
		expect(reloadPage).toHaveBeenCalledExactlyOnceWith({ force: true })
	})

	it("does not warn for the expected read-only scope of a protected branch", async ({
		expect,
	}) => {
		seedBranches({ branchId: BRANCH_ID, protected: true })
		await mountContainer()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("shows a member the read-only document without a warning", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("member"))
		await mountContainer()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("warns a member who edits the document when the connection is read-only", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("member"))
		seedQueryData(["documents", "tree"], [treeElement("editor")])
		await mountContainer()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await passWarningDelay()

		expect(showToastMessageMock).toHaveBeenCalledExactlyOnceWith(
			"warning",
			t("editor.readonly-error.title"),
			t("editor.readonly-error.description"),
			{
				label: t("editor.reload-page"),
				onClick: expect.any(Function) as () => void,
			},
		)
	})

	it("shows a viewer of the document the read-only connection without a warning", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("member"))
		seedQueryData(["documents", "tree"], [treeElement("viewer")])
		await mountContainer()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await passWarningDelay()

		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("holds the warning back from an editor who comes back as a viewer", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("member"))
		mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("member"),
			"GET",
		)
		seedQueryData(["documents", "tree"], [treeElement("editor")])
		const treeReads = mockEndpoint("GET", "/api/documents/tree", () => [
			treeElement("viewer"),
		])
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		await passWarningDelay()

		expect(treeReads).toHaveLength(1)
		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("holds the warning back when the role read fails", async ({ expect }) => {
		seedAuthOrganization(organization("member"))
		mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("member"),
			"GET",
		)
		seedQueryData(["documents", "tree"], [treeElement("editor")])
		mockEndpoint("GET", "/api/documents/tree", () => {
			throw createError({ status: 500 })
		})
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("warns once a later reconnect reads the role after a failed read", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("member"))
		mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("member"),
			"GET",
		)
		seedQueryData(["documents", "tree"], [treeElement("editor")])
		let treeFails = true
		const treeReads = mockEndpoint("GET", "/api/documents/tree", () => {
			if (treeFails) {
				throw createError({ status: 500 })
			}

			return [treeElement("editor")]
		})
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		expect(showToastMessageMock).not.toHaveBeenCalled()
		treeFails = false

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		await passWarningDelay()

		// the failed read is sent twice, because a failed GET is retried once
		expect(treeReads).toHaveLength(3)
		expect(showToastMessageMock).toHaveBeenCalledTimes(1)
		expect(showToastMessageMock).toHaveBeenCalledWith(
			"warning",
			t("editor.readonly-error.title"),
			t("editor.readonly-error.description"),
			expect.objectContaining({ label: t("editor.reload-page") }),
		)
	})

	it("reads the role again once a connection comes back", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("member"))
		const reads = mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("owner"),
			"GET",
		)
		seedQueryData(["documents", "tree"], [])
		const treeReads = mockEndpoint("GET", "/api/documents/tree", () => [])
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await nextTick()
		expect(reads).toHaveLength(0)
		expect(treeReads).toHaveLength(0)

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await settleMutations()
		await passWarningDelay()

		expect(reads).toHaveLength(1)
		expect(treeReads).toHaveLength(1)
		expect(useEditorMeta().isEditable.value).toBe(true)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("holds the warning back from an owner who comes back as a member", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("owner"))
		const reads = mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("member"),
			"GET",
		)
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		await passWarningDelay()

		expect(reads).toHaveLength(1)
		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	// in the diff view a second connection reconnects too, and its role read
	// replaces the first one before that one answers
	it("holds the warning back until the latest role read has answered", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("owner"))
		mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("member"),
			"GET",
		)
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await nextTick()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		await passWarningDelay()

		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	// a read-only connection that turns writable and back starts a second
	// wait while the first still runs
	it("warns once when the connection turns read-only again during the role read", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("owner"))
		mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("owner"),
			"GET",
		)
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await nextTick()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		await passWarningDelay()

		expect(showToastMessageMock).toHaveBeenCalledTimes(1)
	})

	it("warns an owner whose connection comes back read-only for another reason", async ({
		expect,
	}) => {
		seedAuthOrganization(organization("owner"))
		mockAuthEndpoint(
			"organization/get-full-organization",
			() => organization("owner"),
			"GET",
		)
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await nextTick()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await settleMutations()
		await passWarningDelay()

		expect(showToastMessageMock).toHaveBeenCalledExactlyOnceWith(
			"warning",
			t("editor.readonly-error.title"),
			t("editor.readonly-error.description"),
			{
				label: t("editor.reload-page"),
				onClick: expect.any(Function) as () => void,
			},
		)
	})

	it("waits for branch metadata before warning about a read-only connection", async ({
		expect,
	}) => {
		seedBranches()
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await nextTick()
		expect(showToastMessageMock).not.toHaveBeenCalled()

		seedBranches({ branchId: BRANCH_ID, protected: false })
		await passWarningDelay()

		expect(showToastMessageMock).toHaveBeenCalledTimes(1)
	})

	// turning review off unprotects main in the branch list first, and only
	// then does main's connection come back writable
	it("does not warn when the connection may write again soon after the branch is unprotected", async ({
		expect,
	}) => {
		seedBranches({ branchId: BRANCH_ID, protected: true })
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		seedBranches({ branchId: BRANCH_ID, protected: false })
		await vi.advanceTimersByTimeAsync(4_000)

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await passWarningDelay()

		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("does not repeat the warning on reconnection or metadata refresh", async ({
		expect,
	}) => {
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await passWarningDelay()

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		seedBranches({ branchId: BRANCH_ID, protected: false })
		await passWarningDelay()

		expect(showToastMessageMock).toHaveBeenCalledTimes(1)
	})

	it("keeps preloaded read-only branches from locking the active writable branch", async ({
		expect,
	}) => {
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		await mountContainer()

		providerFor(TARGET_BRANCH_ID).options.onAuthenticated({
			scope: "readonly",
		})
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(true)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("restores editing when the active connection regains write access", async ({
		expect,
	}) => {
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await nextTick()
		expect(useEditorMeta().isEditable.value).toBe(false)

		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "read-write" })
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(true)
		expect(showToastMessageMock).not.toHaveBeenCalled()
	})

	it("warns when a previously preloaded read-only branch becomes active", async ({
		expect,
	}) => {
		seedBranches(
			{ branchId: BRANCH_ID, protected: false },
			{ branchId: TARGET_BRANCH_ID, protected: false },
		)
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		await mountContainer()
		providerFor(TARGET_BRANCH_ID).options.onAuthenticated({
			scope: "readonly",
		})
		await nextTick()
		expect(showToastMessageMock).not.toHaveBeenCalled()

		useEditorStore().updateActiveBranchId(TARGET_BRANCH_ID)
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).toHaveBeenCalledTimes(1)
	})

	it("clears the connection's read-only state when the container unmounts", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await nextTick()
		wrapper.unmount()

		expect(useEditorMeta().isEditable.value).toBe(true)
	})

	it("keeps editing disabled when switching between two read-only connections", async ({
		expect,
	}) => {
		seedBranches(
			{ branchId: BRANCH_ID, protected: false },
			{ branchId: TARGET_BRANCH_ID, protected: false },
		)
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		await mountContainer()
		providerFor(BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		providerFor(TARGET_BRANCH_ID).options.onAuthenticated({ scope: "readonly" })
		await nextTick()

		useEditorStore().updateActiveBranchId(TARGET_BRANCH_ID)
		await passWarningDelay()

		expect(useEditorMeta().isEditable.value).toBe(false)
		expect(showToastMessageMock).toHaveBeenCalledTimes(1)
	})

	it("stays quiet for any other realtime message", async ({ expect }) => {
		const consoleError = vi.spyOn(console, "error").mockImplementation(() => {
			return undefined
		})
		await mountContainer()
		showToastMessageMock.mockClear()
		providerFor(BRANCH_ID).options.onStateless({
			payload: JSON.stringify({ type: "info" }),
		})

		expect(consoleError).toHaveBeenCalledTimes(0)
		expect(showToastMessageMock).toHaveBeenCalledTimes(0)
	})

	it("keeps a protected branch read-only", async ({ expect }) => {
		seedBranches({ branchId: BRANCH_ID, protected: true })
		await mountContainer()

		expect(useEditorMeta().isEditable.value).toBe(false)
	})

	it("lets an unprotected branch be edited", async ({ expect }) => {
		await mountContainer()

		expect(useEditorMeta().isEditable.value).toBe(true)
	})

	it("keeps an unknown branch read-only", async ({ expect }) => {
		seedBranches({ branchId: TARGET_BRANCH_ID, protected: false })
		await mountContainer()

		expect(useEditorMeta().isEditable.value).toBe(false)
	})

	it("keeps read mode once the reader switches to it", async ({ expect }) => {
		await mountContainer()

		useEditorMeta().toggleIsEditable()
		await nextTick()

		expect(useEditorMeta().isEditable.value).toBe(false)
	})

	it("keeps a protected branch read-only whatever the reader prefers", async ({
		expect,
	}) => {
		seedBranches({ branchId: BRANCH_ID, protected: true })
		await mountContainer()

		useEditorMeta().setEditable(true)
		await nextTick()

		expect(useEditorMeta().isEditable.value).toBe(false)
	})

	it("caps and centers the editor column in compact view", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		const column = wrapper.find(".editor-scroll-highlight-container")
		expect(column.classes()).toContain("max-w-320")
		expect(column.classes()).toContain("mx-auto")
		expect(column.attributes("data-compact-view")).toBe("")
	})

	it("lets the editor column fill a main area narrower than the cap", async ({
		expect,
	}) => {
		useEditorStore().updateMainAreaWidth(1000)
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		const column = wrapper.find(".editor-scroll-highlight-container")
		expect(column.classes()).not.toContain("max-w-320")
		expect(column.attributes("data-compact-view")).toBeUndefined()
	})

	it("lets the editor column fill the page in full view", async ({
		expect,
	}) => {
		useEditorMeta().toggleCompactView()
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		const column = wrapper.find(".editor-scroll-highlight-container")
		expect(column.classes()).not.toContain("max-w-320")
		expect(column.classes()).not.toContain("mx-auto")
		expect(column.attributes("data-compact-view")).toBeUndefined()
	})

	it("passes the content editor on once it is ready", async ({ expect }) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		const editor = fakeEditor()

		emitFrom(wrapper, "ContentEditor", "editor-ready", editor)
		await nextTick()

		expect(wrapper.emitted("editor-ready")).toEqual([[editor]])
	})

	it("passes the name editor on once it is ready", async ({ expect }) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		const editor = { setEditable: vi.fn() }

		emitFrom(wrapper, "NameEditor", "editor-ready", editor)
		await nextTick()

		expect(wrapper.emitted("name-editor-ready")).toEqual([[editor]])
	})

	it("makes the editors read-only on a protected branch", async ({
		expect,
	}) => {
		seedBranches({ branchId: BRANCH_ID, protected: true })
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		const editor = { setEditable: vi.fn() }

		emitFrom(wrapper, "NameEditor", "editor-ready", editor)
		await nextTick()

		expect(editor.setEditable).toHaveBeenCalledWith(false)
	})

	it("hides the content editor and shows the diff while a diff is on", async ({
		expect,
	}) => {
		useEditorStore().updateTargetBranchId(TARGET_BRANCH_ID)
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)
		// the diff renders against the content editor, so it only appears
		// once ContentEditor has handed one over
		emitFrom(wrapper, "ContentEditor", "editor-ready", fakeEditor())

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.findComponent({ name: "DiffEditor" }).exists()).toBe(true)
	})

	it("shows no diff without a branch to compare against", async ({
		expect,
	}) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.findComponent({ name: "DiffEditor" }).exists()).toBe(false)
	})

	it("shows no diff of a branch against itself", async ({ expect }) => {
		useEditorStore().updateTargetBranchId(BRANCH_ID)
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		useEditorStore().setReviewableDiffActive(true)
		await nextTick()

		expect(wrapper.findComponent({ name: "DiffEditor" }).exists()).toBe(false)
	})

	it("passes a live icon change on", async ({ expect }) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		emitFrom(wrapper, "NameEditor", "updated-live-icon", "mingcute:at-fill")
		await nextTick()

		expect(wrapper.emitted("updated-live-icon")).toEqual([["mingcute:at-fill"]])
	})

	it("passes a settings request on", async ({ expect }) => {
		const wrapper = await mountContainer()
		await sync(BRANCH_ID)

		emitFrom(wrapper, "ContentEditor", "open-settings", "github")
		await nextTick()

		expect(wrapper.emitted("open-settings")).toEqual([["github"]])
	})

	it("closes every branch sync when it is taken down", async ({ expect }) => {
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		const wrapper = await mountContainer()
		wrapper.unmount()

		expect(providers.created.map((entry) => entry.destroyed)).toEqual([
			true,
			true,
		])
		expect(at(providers.created, 0).destroyed).toBe(true)
	})

	// closing a tab unmounts nothing, so without this everyone else keeps
	// seeing this user's caret until the socket is noticed as gone
	it("closes every branch sync when the tab goes away", async ({ expect }) => {
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		await mountContainer()
		window.dispatchEvent(pagehide(false))

		expect(providers.created.map((entry) => entry.destroyed)).toEqual([
			true,
			true,
		])
	})

	it("keeps the branch syncs when the page is only cached", async ({
		expect,
	}) => {
		useEditorStore().updatePreloadedBranchIds([TARGET_BRANCH_ID])
		await mountContainer()
		window.dispatchEvent(pagehide(true))

		expect(providers.created.map((entry) => entry.destroyed)).toEqual([
			false,
			false,
		])
	})
})

// the organization as better-auth lists it, with the signed-in user as its
// one member
function organization(role: string) {
	return {
		id: "org-1",
		members: [
			{
				id: "m1",
				userId: USER_ID,
				role: role,
				user: { id: USER_ID, name: "Me" },
			},
		],
	}
}

function treeElement(role: DocumentRole): DocumentTreeElement {
	return {
		id: DOCUMENT_ID,
		documentName: "Runbook",
		icon: "lucide:file",
		protected: false,
		role: role,
	}
}
