import { mockNuxtImport, mountSuspended } from "@nuxt/test-utils/runtime"
import { setInfiniteQueryData } from "@pinia/colada"
import { enableAutoUnmount, flushPromises } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockDeferredEndpoint,
	mockEndpoint,
	runInApp,
	seedQueryData,
} from "~/composables/api/test-helpers"
import NotificationBox from "./NotificationBox.vue"
import {
	at,
	findButtonByText,
	mockAuthOrganization,
	raisedToasts,
	renderedIconNames,
	seedAuthOrganization,
	seedAuthSession,
	settleMutations,
	t,
} from "./test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// opening a notification navigates; the destination it picks is the whole
// behaviour, and the test app has no page to land on
const navigateToMock = vi.hoisted(() => vi.fn())
mockNuxtImport("navigateTo", () => navigateToMock)

// happy-dom lays nothing out, so the real scroll watcher would see the list
// as always at its end. The box's callbacks are driven by hand instead.
const infiniteScroll = vi.hoisted(() => ({
	load: (): unknown => undefined,
	canLoadMore: (): boolean => false,
}))
mockNuxtImport(
	"useInfiniteScroll",
	() =>
		(
			_element: unknown,
			onLoadMore: () => unknown,
			options: { canLoadMore: () => boolean },
		) => {
			infiniteScroll.load = onLoadMore
			infiniteScroll.canLoadMore = options.canLoadMore
		},
)

const DOC_ID = "doc1".padEnd(20, "0")
const USER_ID = "user".padEnd(20, "0")
const RULES_URL = `/api/documents/${DOC_ID}/access/rules`
const RULES_KEY = ["documents", DOC_ID, "access", "rules"]
const OTHER_ADMIN: DocumentGrant = {
	subject: { type: "user", id: "other-admin" },
	role: "admin",
	maintainer: false,
}
const OTHER_MAINTAINER: DocumentGrant = {
	subject: { type: "user", id: "other-maintainer" },
	role: "editor",
	maintainer: true,
}
const COMMENT_METADATA = {
	userId: USER_ID,
	documentId: DOC_ID,
	branchId: "b",
	commentId: "c",
	anchorBlockId: null,
}

// the query cache, the pinia websocket store and the vue-sonner module
// mock are all app-wide singletons every mount in the file shares
describe("<NotificationBox>", { concurrent: false }, () => {
	// the box keeps a clock and a polling query running while mounted
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		navigateToMock.mockReset()
		vi.setSystemTime(new Date(2026, 2, 14, 12, 0, 0))
		// a successful mark-read invalidates both notification queries; without
		// these the refetch rejects and drags the mutation down with it, so the
		// failure toast lands in whichever test is running by then
		mockEndpoint("GET", "/api/notifications", () => ({
			notifications: [],
			pageCount: 1,
		}))
		mockEndpoint("GET", "/api/notifications/count", () => ({ count: 0 }))
	})

	afterEach(() => {
		disposeMockEndpoints()
		vi.useRealTimers()
	})

	it("says the inbox is empty when there are no notifications", async ({
		expect,
	}) => {
		seedNotifications([])
		const wrapper = await mountBox()

		expect(wrapper.text()).toContain(t("notification.empty-title"))
	})

	it("lists one row per notification", async ({ expect }) => {
		seedNotifications([makeNotification(), makeNotification({ id: "notif-2" })])
		const wrapper = await mountBox()

		expect(rows(wrapper)).toHaveLength(2)
	})

	it("groups the notifications under the day they arrived", async ({
		expect,
	}) => {
		seedNotifications([
			makeNotification({ id: "n1", createdAt: new Date(2026, 2, 14, 9) }),
			makeNotification({ id: "n2", createdAt: new Date(2026, 2, 13, 9) }),
			makeNotification({ id: "n3", createdAt: new Date(2026, 2, 13, 8) }),
			makeNotification({ id: "n4", createdAt: new Date(2026, 2, 2, 9) }),
		])
		const wrapper = await mountBox()

		expect(
			wrapper.findAll("section").map((section) => ({
				day: section.get("h3").text(),
				rows: section.findAll("[role='link']").length,
			})),
		).toEqual([
			{ day: t("notification.days.today"), rows: 1 },
			{ day: t("notification.days.yesterday"), rows: 2 },
			{ day: t("notification.days.earlier"), rows: 1 },
		])
	})

	it("leaves out a day without notifications", async ({ expect }) => {
		seedNotifications([
			makeNotification({ createdAt: new Date(2026, 2, 2, 9) }),
		])
		const wrapper = await mountBox()

		expect(wrapper.findAll("h3").map((heading) => heading.text())).toEqual([
			t("notification.days.earlier"),
		])
	})

	it("shows a notification the next page repeats only once", async ({
		expect,
	}) => {
		seedPages([
			[makeNotification({ id: "n1" }), makeNotification({ id: "n2" })],
			[makeNotification({ id: "n2" }), makeNotification({ id: "n3" })],
		])
		const wrapper = await mountBox()

		expect(rows(wrapper)).toHaveLength(3)
	})

	it("names the page the notification is about", async ({ expect }) => {
		seedTree()
		seedNotifications([makeNotification()])
		const wrapper = await mountBox()

		expect(wrapper.text()).toContain("Runbook")
	})

	it("names the member who commented", async ({ expect }) => {
		seedAuthOrganization({
			members: [{ userId: USER_ID, user: { name: "Ada" } }],
		})
		seedNotifications([
			makeNotification({
				code: NotificationCode.DocumentNewComment,
				metadata: COMMENT_METADATA,
			}),
		])
		const wrapper = await mountBox()

		expect(wrapper.text()).toContain(
			t("notification.messages.document-new-comment-description", {
				user: "Ada",
			}),
		)
	})

	it("calls a commenter who left the organization a deleted user", async ({
		expect,
	}) => {
		seedAuthOrganization({ members: [] })
		seedNotifications([
			makeNotification({
				code: NotificationCode.DocumentNewComment,
				metadata: COMMENT_METADATA,
			}),
		])
		const wrapper = await mountBox()

		expect(wrapper.text()).toContain(
			t("notification.messages.document-new-comment-description", {
				user: t("general.deleted-user"),
			}),
		)
	})

	it("closes the box when its collapse button is pressed", async ({
		expect,
	}) => {
		seedNotifications([])
		const wrapper = await mountBox()
		await findButtonByText(
			wrapper,
			t("notification.actions.close-notification-box"),
		).trigger("click")

		expect(wrapper.emitted("close-notification-box")).toHaveLength(1)
	})

	describe("loading more", { concurrent: false }, () => {
		it.for([
			{ name: "offers more while the server has pages", input: 2 },
			{ name: "offers no more on the last page", input: 1 },
		])("$name", async ({ input }, { expect }) => {
			seedPages([[makeNotification()]], input)
			await mountBox()

			expect(infiniteScroll.canLoadMore()).toBe(input > 1)
		})

		it("adds the next page when the list nears its end", async ({ expect }) => {
			disposeMockEndpoints()
			const listCalls = mockEndpoint("GET", "/api/notifications", () => ({
				notifications: [makeNotification({ id: "notif-2" })],
				pageCount: 2,
			}))
			seedPages([[makeNotification()]], 2)
			const wrapper = await mountBox()

			await infiniteScroll.load()
			await flushPromises()

			expect(rows(wrapper)).toHaveLength(2)
			expect(listCalls).toHaveLength(1)
			expect(listCalls[0]?.query).toEqual({ limit: "50", page: "2" })
		})

		it("stops asking for more once a page fails to load", async ({
			expect,
		}) => {
			disposeMockEndpoints()
			// the client retries a GET once on a 5xx, which a 400 keeps out
			// of the count
			const listCalls = mockEndpoint("GET", "/api/notifications", () => {
				throw createError({ status: 400 })
			})
			seedPages([[makeNotification()]], 2)
			const wrapper = await mountBox()

			await infiniteScroll.load()
			await flushPromises()

			expect(infiniteScroll.canLoadMore()).toBe(false)
			expect(rows(wrapper)).toHaveLength(1)
			expect(listCalls).toHaveLength(1)
		})

		it("shows a spinner while the next page loads", async ({ expect }) => {
			disposeMockEndpoints()
			const list = mockDeferredEndpoint("GET", "/api/notifications")
			seedPages([[makeNotification()]], 2)
			const wrapper = await mountBox()

			const loading = infiniteScroll.load()
			await list.reached
			await nextTick()

			expect(renderedIconNames(wrapper)).toContain(
				"svg-spinners:blocks-shuffle-3",
			)

			// settle the held request so nothing stays in flight
			list.resolve({ notifications: [], pageCount: 2 })
			await loading
			await flushPromises()
			expect(renderedIconNames(wrapper)).not.toContain(
				"svg-spinners:blocks-shuffle-3",
			)
		})
	})

	describe("marking as read", { concurrent: false }, () => {
		it("marks a single notification read", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				"/api/notifications/read-status",
				() => ({}),
			)
			seedNotifications([makeNotification()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.mark-read"),
			).trigger("click")
			await flushPromises()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ ids: ["notif-1"] })
		})

		it("warns when marking a single notification read fails", async ({
			expect,
		}) => {
			mockEndpoint("PUT", "/api/notifications/read-status", () => {
				throw createError({ status: 500 })
			})
			seedNotifications([makeNotification()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.mark-read"),
			).trigger("click")
			await flushPromises()

			expect(toast.custom).toHaveBeenCalledTimes(1)
		})

		it("marks every notification read with an empty id list", async ({
			expect,
		}) => {
			const calls = mockEndpoint(
				"PUT",
				"/api/notifications/read-status",
				() => ({}),
			)
			seedNotifications([makeNotification()], 1)
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.read-all-button"),
			).trigger("click")
			await flushPromises()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ ids: [] })
		})

		it("offers to mark everything read while a page not loaded yet holds unread ones", async ({
			expect,
		}) => {
			seedNotifications([makeNotification({ read: true })], 3)
			const wrapper = await mountBox()

			expect(
				findButtonByText(wrapper, t("notification.read-all-button")).exists(),
			).toBe(true)
		})

		it("hides the button when nothing is unread", async ({ expect }) => {
			seedNotifications([makeNotification({ read: true })], 0)
			const wrapper = await mountBox()

			expect(
				wrapper
					.findAll("button")
					.some((b) => b.text().includes(t("notification.read-all-button"))),
			).toBe(false)
		})

		it("warns when marking everything read fails", async ({ expect }) => {
			mockEndpoint("PUT", "/api/notifications/read-status", () => {
				throw createError({ status: 500 })
			})
			seedNotifications([makeNotification()], 1)
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.read-all-button"),
			).trigger("click")
			await flushPromises()

			expect(toast.custom).toHaveBeenCalledTimes(1)
		})
	})

	describe("navigation", { concurrent: false }, () => {
		it.for([
			{
				name: "opens a review request at the document",
				notification: {
					code: NotificationCode.DocumentReviewRequest,
					metadata: { userId: USER_ID, documentId: DOC_ID, branchId: "b" },
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b`,
			},
			{
				name: "opens a triggered hook at its block",
				notification: {
					code: NotificationCode.DocumentHookTriggered,
					metadata: {
						documentId: DOC_ID,
						branchId: "b",
						blockId: "block-7",
						type: DocumentHookType.URLWatcher,
					},
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b#block-7`,
			},
			{
				name: "opens a triggered page-wide hook at the document",
				notification: {
					code: NotificationCode.DocumentHookTriggered,
					metadata: {
						documentId: DOC_ID,
						branchId: "b",
						blockId: null,
						type: DocumentHookType.URLWatcher,
					},
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b`,
			},
			{
				name: "opens a hook that needs attention at the block it watches",
				notification: {
					code: NotificationCode.DocumentHookNeedsAttention,
					metadata: {
						documentId: DOC_ID,
						branchId: "b",
						blockId: "block-7",
						type: DocumentHookType.URLWatcher,
					},
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b#block-7`,
			},
			{
				name: "opens a new comment at the block it is anchored to",
				notification: {
					code: NotificationCode.DocumentNewComment,
					metadata: { ...COMMENT_METADATA, anchorBlockId: "block-3" },
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b#block-3`,
			},
			{
				name: "opens an unanchored comment at the document",
				notification: {
					code: NotificationCode.DocumentNewComment,
					metadata: COMMENT_METADATA,
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b`,
			},
			{
				name: "opens a comment reply at the block it is anchored to",
				notification: {
					code: NotificationCode.DocumentNewCommentReply,
					metadata: {
						...COMMENT_METADATA,
						commentReplyId: "r",
						anchorBlockId: "block-4",
					},
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b#block-4`,
			},
			{
				name: "opens an unanchored comment reply at the document",
				notification: {
					code: NotificationCode.DocumentNewCommentReply,
					metadata: { ...COMMENT_METADATA, commentReplyId: "r" },
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b`,
			},
			{
				name: "opens a resolved comment at the block it is anchored to",
				notification: {
					code: NotificationCode.DocumentCommentResolved,
					metadata: { ...COMMENT_METADATA, anchorBlockId: "block-5" },
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b#block-5`,
			},
			{
				name: "opens a document left without a maintainer",
				notification: {
					code: NotificationCode.DocumentMaintainerMissing,
					metadata: { documentId: DOC_ID, branchId: "b" },
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b`,
			},
			{
				name: "opens a document left without an admin",
				notification: {
					code: NotificationCode.DocumentAdminMissing,
					metadata: { documentId: DOC_ID, branchId: "b" },
				},
				expected: `/acme/Runbook-${DOC_ID}?branch=b`,
			},
		])("$name", async ({ notification, expected }, { expect }) => {
			const calls = mockEndpoint(
				"PUT",
				"/api/notifications/read-status",
				() => ({}),
			)
			mockAuthOrganization({ id: "org-1", slug: "acme", members: [] })
			seedTree()
			seedNotifications([makeNotification(notification)])
			const wrapper = await mountBox()

			await at(rows(wrapper), 0).trigger("click")
			await flushPromises()

			expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(expected)
			expect(calls.map((call) => call.body)).toEqual([{ ids: ["notif-1"] }])
		})

		it("goes nowhere for a notification code it does not know", async ({
			expect,
		}) => {
			mockAuthOrganization({ id: "org-1", slug: "acme", members: [] })
			seedTree()
			seedNotifications([makeNotification({ code: "notification.unknown" })])
			const wrapper = await mountBox()

			await at(rows(wrapper), 0).trigger("click")
			await flushPromises()

			expect(navigateToMock).toHaveBeenCalledTimes(0)
		})

		it("stays put when the notification's document no longer exists", async ({
			expect,
		}) => {
			seedAuthOrganization({ slug: "acme", members: [] })
			seedNotifications([makeNotification()])
			const wrapper = await mountBox()

			await at(rows(wrapper), 0).trigger("click")
			await flushPromises()

			expect(navigateToMock).toHaveBeenCalledTimes(0)
		})
	})

	describe("becoming a maintainer", { concurrent: false }, () => {
		beforeEach(() => {
			seedAuthSession({ id: USER_ID, name: "ada" })
			seedTree("admin")
			seedQueryData(["documents", DOC_ID, "maintainers"], [])
			mockEndpoint("GET", "/api/access-groups", () => [])
			mockEndpoint("GET", "/api/documents/tree", () => [])
			mockEndpoint("GET", `/api/documents/${DOC_ID}/maintainers`, () => [])
		})

		it("makes the reader an admin and maintainer of a document without an admin and marks the notice read", async ({
			expect,
		}) => {
			mockRules([])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const read = mockDeferredEndpoint("PUT", "/api/notifications/read-status")
			seedNotifications([maintainerMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await read.reached
			read.resolve({})
			await settleMutations()

			expect.soft(updates.map((call) => call.body)).toEqual([
				{
					everyone: "viewer",
					grants: [
						{
							subject: { type: "user", id: USER_ID },
							role: "admin",
							maintainer: true,
						},
					],
				},
			])
			expect
				.soft(read.calls.map((call) => call.body))
				.toEqual([{ ids: ["notif-1"] }])
			expect.soft(navigateToMock).toHaveBeenCalledTimes(0)
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("notification.toasts.became-admin-and-maintainer", {
						page: "Runbook",
					}),
				}),
			])
		})

		it("makes the reader only a maintainer through their own editor grant", async ({
			expect,
		}) => {
			const ownEditor: DocumentGrant = {
				subject: { type: "user", id: USER_ID },
				role: "editor",
				maintainer: false,
			}
			mockRules([OTHER_ADMIN, ownEditor])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const read = mockDeferredEndpoint("PUT", "/api/notifications/read-status")
			seedNotifications([maintainerMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await read.reached
			read.resolve({})
			await settleMutations()

			expect.soft(updates.map((call) => call.body)).toEqual([
				{
					everyone: "viewer",
					grants: [OTHER_ADMIN, { ...ownEditor, maintainer: true }],
				},
			])
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("notification.toasts.became-maintainer", {
						page: "Runbook",
					}),
				}),
			])
		})

		it("says the reader became admin too when the document's admin grants them nothing", async ({
			expect,
		}) => {
			mockRules([OTHER_ADMIN])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const read = mockDeferredEndpoint("PUT", "/api/notifications/read-status")
			seedNotifications([maintainerMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await read.reached
			read.resolve({})
			await settleMutations()

			expect.soft(updates.map((call) => call.body)).toEqual([
				{
					everyone: "viewer",
					grants: [
						OTHER_ADMIN,
						{
							subject: { type: "user", id: USER_ID },
							role: "admin",
							maintainer: true,
						},
					],
				},
			])
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("notification.toasts.became-admin-and-maintainer", {
						page: "Runbook",
					}),
				}),
			])
		})

		it("says so and saves nothing when the reader already maintains the document", async ({
			expect,
		}) => {
			mockEndpoint("GET", `/api/documents/${DOC_ID}/maintainers`, () => [
				USER_ID,
			])
			mockRules([])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const read = mockDeferredEndpoint("PUT", "/api/notifications/read-status")
			seedNotifications([maintainerMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await read.reached
			read.resolve({})
			await settleMutations()

			expect.soft(updates).toHaveLength(0)
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("notification.toasts.already-maintainer", {
						page: "Runbook",
					}),
				}),
			])
		})

		it("warns and leaves the notice unread when the change fails", async ({
			expect,
		}) => {
			mockRules([])
			const update = mockDeferredEndpoint("PUT", RULES_URL)
			const reads = mockEndpoint(
				"PUT",
				"/api/notifications/read-status",
				() => ({}),
			)
			seedNotifications([maintainerMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await update.reached
			update.reject(createError({ status: 500 }))
			await settleMutations()

			expect.soft(toast.custom).toHaveBeenCalledTimes(1)
			expect.soft(reads).toHaveLength(0)
		})
	})

	describe("becoming an admin", { concurrent: false }, () => {
		beforeEach(() => {
			seedAuthSession({ id: USER_ID, name: "ada" })
			seedTree("admin")
			seedQueryData(["access", "groups"], [])
			mockEndpoint("GET", "/api/access-groups", () => [])
			mockEndpoint("GET", "/api/documents/tree", () => [])
			mockEndpoint("GET", `/api/documents/${DOC_ID}/maintainers`, () => [])
		})

		it("makes the reader an admin of a document that keeps a maintainer and marks the notice read", async ({
			expect,
		}) => {
			seedQueryData(RULES_KEY, makeOwnRules([OTHER_MAINTAINER]))
			mockRules([OTHER_MAINTAINER])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const read = mockDeferredEndpoint("PUT", "/api/notifications/read-status")
			seedNotifications([adminMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await read.reached
			read.resolve({})
			await settleMutations()

			expect.soft(updates.map((call) => call.body)).toEqual([
				{
					everyone: "viewer",
					grants: [
						OTHER_MAINTAINER,
						{
							subject: { type: "user", id: USER_ID },
							role: "admin",
							maintainer: false,
						},
					],
				},
			])
			expect
				.soft(read.calls.map((call) => call.body))
				.toEqual([{ ids: ["notif-1"] }])
			expect.soft(navigateToMock).toHaveBeenCalledTimes(0)
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("notification.toasts.became-admin", { page: "Runbook" }),
				}),
			])
		})

		it("says so and saves nothing when the document has an admin again", async ({
			expect,
		}) => {
			// the row still sees no admin, but the action reads the rules again
			// and finds one
			seedQueryData(RULES_KEY, makeOwnRules([]))
			mockRules([OTHER_ADMIN])
			const updates = mockEndpoint("PUT", RULES_URL, () => null)
			const read = mockDeferredEndpoint("PUT", "/api/notifications/read-status")
			seedNotifications([adminMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await read.reached
			read.resolve({})
			await settleMutations()

			expect.soft(updates).toHaveLength(0)
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("notification.toasts.has-admin", { page: "Runbook" }),
				}),
			])
		})

		it("warns and leaves the notice unread when the change fails", async ({
			expect,
		}) => {
			seedQueryData(RULES_KEY, makeOwnRules([]))
			mockRules([])
			const update = mockDeferredEndpoint("PUT", RULES_URL)
			const reads = mockEndpoint(
				"PUT",
				"/api/notifications/read-status",
				() => ({}),
			)
			seedNotifications([adminMissing()])
			const wrapper = await mountBox()

			await findButtonByText(
				wrapper,
				t("notification.actions.become-one"),
			).trigger("click")
			await update.reached
			update.reject(createError({ status: 500 }))
			await settleMutations()

			expect.soft(toast.custom).toHaveBeenCalledTimes(1)
			expect.soft(reads).toHaveLength(0)
		})
	})

	describe("websocket updates", { concurrent: false }, () => {
		it("subscribes to notification creations while mounted", async ({
			expect,
		}) => {
			const subscribe = vi.fn().mockReturnValue(vi.fn())
			useWebSocketStateStore().state = { subscribe } as never
			seedNotifications([])
			await mountBox()

			expect(subscribe).toHaveBeenCalledTimes(1)
			expect(subscribe.mock.calls[0]?.[0]).toBe(WS_NOTIFICATION_CREATION_TOPIC)
			useWebSocketStateStore().state = null
		})

		it("unsubscribes when it goes away", async ({ expect }) => {
			const unsubscribe = vi.fn()
			useWebSocketStateStore().state = {
				subscribe: vi.fn().mockReturnValue(unsubscribe),
			} as never
			seedNotifications([])
			const wrapper = await mountBox()
			wrapper.unmount()

			expect(unsubscribe).toHaveBeenCalledTimes(1)
			useWebSocketStateStore().state = null
		})
	})
})

function makeNotification(overrides: Record<string, unknown> = {}) {
	return {
		id: "notif-1",
		userId: USER_ID,
		organizationId: "org-1",
		code: NotificationCode.DocumentReviewRequest,
		metadata: { userId: USER_ID, documentId: DOC_ID, branchId: "branch-1" },
		read: false,
		createdAt: new Date(2026, 2, 14, 11, 0, 0),
		...overrides,
	}
}

function adminMissing() {
	return makeNotification({
		code: NotificationCode.DocumentAdminMissing,
		metadata: { documentId: DOC_ID, branchId: "b" },
	})
}

function makeOwnRules(grants: DocumentGrant[]): DocumentAccessRules {
	return {
		sourceDocumentId: DOC_ID,
		inherited: false,
		everyone: "viewer",
		grants: grants,
		canManage: true,
	}
}

function mockRules(grants: DocumentGrant[]) {
	mockEndpoint("GET", RULES_URL, () => makeOwnRules(grants))
}

function maintainerMissing() {
	return makeNotification({
		code: NotificationCode.DocumentMaintainerMissing,
		metadata: { documentId: DOC_ID, branchId: "b" },
	})
}

// seeds the pages the box has loaded so far, out of pageCount on the server
function seedPages(pages: unknown[][], pageCount = pages.length, unread = 0) {
	// a plain seed leaves the entry without its paging state, and the
	// box's query cannot mount on it
	runInApp(() => {
		setInfiniteQueryData(useQueryCache(), ["notifications", "list", 50], {
			pages: pages.map((notifications) => ({
				notifications: notifications,
				pageCount: pageCount,
			})),
			pageParams: pages.map((_page, index) => index + 1),
		})
	})
	seedQueryData(["notifications", "count", false], { count: unread })
}

function seedNotifications(notifications: unknown[], unread = 0) {
	seedPages([notifications], 1, unread)
}

function seedTree(role?: DocumentRole) {
	seedQueryData(
		["documents", "tree"],
		[
			{
				id: DOC_ID,
				documentName: "Runbook",
				icon: "mingcute:book-2-line",
				protected: false,
				children: null,
				role: role,
			},
		],
	)
}

function mountBox() {
	return mountSuspended(NotificationBox)
}

function rows(wrapper: Awaited<ReturnType<typeof mountBox>>) {
	return wrapper.findAll("[role='link']")
}
