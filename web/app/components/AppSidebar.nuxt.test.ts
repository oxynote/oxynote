import { enableAutoUnmount } from "@vue/test-utils"
import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	runInApp,
	seedQueryData,
} from "~/composables/api/test-helpers"
import { mockNuxtImport } from "@nuxt/test-utils/runtime"
import AppSidebar from "./AppSidebar.vue"
import TagEditMenu from "./TagEditMenu.vue"
import type { SidebarItem } from "./sidebar"
import {
	at,
	clearTeleportedOverlays,
	emitFrom,
	emitFromNth,
	menuItem,
	mockAuthEndpoint,
	mockResourceManagers,
	mountUnderSidebarProvider,
	openSubMenu,
	raisedToasts,
	refuseForRole,
	seedAuthOrganization,
	seedAuthSession,
	seedCapabilities,
	seedPersistentState,
	settleMutations,
	stubViewportMatches,
	t,
} from "./test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// signing out navigates, and the test app has no login page to land on
const navigateToMock = vi.hoisted(() => vi.fn())
mockNuxtImport("navigateTo", () => navigateToMock)

const DOC_ID = "doc1".padEnd(20, "0")
const BRANCH_ID = "br1".padEnd(20, "0")
const PARENT_ID = "parent".padEnd(20, "0")
const TAG_A = "taga".padEnd(20, "0")
const TAG_B = "tagb".padEnd(20, "0")
const RELEASE = {
	version: "0.12.0",
	notesUrl: "https://oxynote.io/blog/oxynote-v0-12",
	updateAvailable: true,
}

function tagElement(id: string, tagName: string, color: string) {
	return {
		id: id,
		tagName: tagName,
		color: color,
		hidden: false,
		documents: [treeElement()],
	}
}

function treeElement() {
	return {
		id: DOC_ID,
		documentName: "Runbook",
		icon: "lucide:file",
		protected: false,
		defaultBranchId: BRANCH_ID,
		role: "admin",
		children: null,
	}
}

// AppSidebar refreshes the tree, the organization and the unread count on
// mount and loads the variables, the user's spotlights and the latest release,
// so every one of them needs an endpoint behind it
function stubQueries(
	options: {
		tree?: unknown[]
		tags?: unknown[]
		unread?: number
		gitHub?: { connected: boolean; configured: boolean }
		slack?: { connected: boolean; configured: boolean }
		star?: () => SpotlightState
		release?: LatestRelease
	} = {},
) {
	mockEndpoint("GET", "/api/documents/tree", () => options.tree ?? [])
	mockEndpoint("GET", "/api/tags/tree", () => options.tags ?? [])
	const variableCalls = mockEndpoint("GET", "/api/variables/tree", () => [])
	mockEndpoint("GET", "/api/notifications/count", () => ({
		count: options.unread ?? 0,
	}))
	mockEndpoint("GET", "/api/users/spotlights", () => ({
		star: options.star?.() ?? null,
	}))
	mockEndpoint("GET", "/api/releases/latest", () => options.release ?? null)
	seedQueryData(
		["github", "connected"],
		options.gitHub ?? { connected: true, configured: true },
	)
	seedQueryData(
		["slack", "connected"],
		options.slack ?? { connected: true, configured: true },
	)

	return { variableCalls }
}

function mountSidebar(props: Record<string, unknown> = {}) {
	return mountUnderSidebarProvider(AppSidebar, {
		props: {
			allInitialSectionsLoaded: true,
			notificationSidebarOpen: false,
			...props,
		},
	})
}

function sidebar(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return wrapper.findComponent(AppSidebar)
}

// each section mounts its own root <SidebarNestedGroup> and every expanded
// row mounts another one below it, so a section's group is the first one
// rendering a row that belongs to it
function groupIndexShowing(
	wrapper: Awaited<ReturnType<typeof mountSidebar>>,
	text: string,
) {
	const index = wrapper
		.findAllComponents({ name: "SidebarNestedGroup" })
		.findIndex((group) => group.text().includes(text))
	if (index === -1) {
		throw new Error(`no sidebar group rendering "${text}"`)
	}

	return index
}

function tagsGroup(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	const group = wrapper.findAll("[data-slot='sidebar-group']").find((el) => {
		const label = el.find("[data-slot='sidebar-group-label']")

		return label.exists() && label.text() === t("sidebar.sections.tags.heading")
	})
	if (!group) {
		throw new Error("no tags section")
	}

	return group
}

// every row starts collapsed in this suite, so the tags section renders
// its tags and nothing below them
function tagRows(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return tagsGroup(wrapper).findAll("[data-item-id]")
}

function tagNames(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return tagRows(wrapper).map((row) => row.text())
}

function tagIds(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return tagRows(wrapper).map((row) => row.attributes("data-item-id"))
}

function tagDraggability(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return wrapper
		.findAllComponents({ name: "SidebarItem" })
		.filter((item) =>
			tagIds(wrapper).includes((item.props("item") as SidebarItem).id),
		)
		.map((item) => (item.props("item") as SidebarItem).draggable)
}

// opens the options menu of the row whose own label carries the given
// text. A row element wraps the rows nested under it, so the match is made
// against its own button rather than its whole subtree.
async function openRowMenu(
	wrapper: Awaited<ReturnType<typeof mountSidebar>>,
	text: string,
) {
	const row = wrapper
		.findAll("[data-item-id]")
		.find((el) =>
			el.get("[data-slot='sidebar-menu-button']").text().includes(text),
		)
	if (!row) {
		throw new Error(`no sidebar row labelled "${text}"`)
	}

	await row.get("[data-slot='dropdown-menu-trigger']").trigger("click")
}

// expands the first tag so the documents carrying it render
async function openFirstTag(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	await at(
		at(tagRows(wrapper), 0).findAll("[data-sidebar='menu-action']"),
		1,
	).trigger("click")
	await nextTick()
}

// the rows of whichever options menu is currently open
function openMenuRows() {
	return Array.from(document.body.querySelectorAll("[role^='menuitem']")).map(
		(el) => el.textContent.trim(),
	)
}

function footerRows(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return wrapper
		.get("[data-slot='sidebar-footer']")
		.findAll("[data-slot='sidebar-menu-button']")
}

// the card's fold sits between the scrolling sections and the footer, and
// the update row is the first row of the footer
function spotlightFold(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return wrapper.get("[data-slot='sidebar-content'] + div")
}

function updateRowFold(wrapper: Awaited<ReturnType<typeof mountSidebar>>) {
	return wrapper.get(
		"[data-slot='sidebar-footer'] [data-slot='sidebar-menu-item']:first-child",
	)
}

function spotlightCloseButton(
	wrapper: Awaited<ReturnType<typeof mountSidebar>>,
) {
	const button = spotlightFold(wrapper)
		.findAll("button")
		.find((el) => el.text() === t("sidebar.spotlight.dismiss"))
	if (!button) {
		throw new Error("no spotlight close button")
	}

	return button
}

function itemNamed(
	wrapper: Awaited<ReturnType<typeof mountSidebar>>,
	name: string,
) {
	const item = wrapper
		.findAll("[data-slot='sidebar-menu-button']")
		.find((el) => el.text().includes(name))
	if (!item) {
		throw new Error(`no sidebar item rendering "${name}"`)
	}

	return item
}

// the query cache, the editor store and the vue-sonner module mock are
// app-wide singletons every mount in the file shares
describe("<AppSidebar>", { concurrent: false }, () => {
	// the sidebar watches the editor store, so one left mounted reacts to the
	// next test's document
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		navigateToMock.mockReset()
		// the sidebar renders into a sheet on narrow viewports; the wide
		// layout is the one these tests read
		stubViewportMatches(false)
		// the collapse state is a persisted singleton every mount in the file
		// shares, and an empty one makes the first section that mounts with
		// expandable rows open them — seeding it non-empty keeps every row
		// closed instead, whatever the tree behind it looks like
		seedPersistentState("sidebar-item-collapse", { seeded: 1 })
		seedAuthOrganization({
			id: "org-1",
			name: "Acme Corp",
			slug: "acme-corp",
			logo: "",
			members: [{ id: "m1", userId: "u1", user: { name: "Ada" } }],
			invitations: [],
		})
	})

	afterEach(() => {
		disposeMockEndpoints()
		// the options menus teleport into the shared <body> and their ids
		// repeat across mounts, so a leftover would answer the next lookup
		clearTeleportedOverlays()
	})

	it("stays blank until the initial sections have loaded", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar({ allInitialSectionsLoaded: false })

		expect(sidebar(wrapper).text()).toBe("")
	})

	it("shows the workspace header", async ({ expect }) => {
		stubQueries()
		const wrapper = await mountSidebar()

		expect(wrapper.text()).toContain("Acme Corp")
	})

	it("offers search and the inbox at the top", async ({ expect }) => {
		stubQueries()
		const wrapper = await mountSidebar()

		expect(wrapper.text()).toContain(t("sidebar.sections.top.search-button"))
		expect(wrapper.text()).toContain(t("sidebar.sections.top.inbox"))
	})

	it("shows the unread notification count on the inbox row", async ({
		expect,
	}) => {
		stubQueries({ unread: 4 })

		const wrapper = await mountSidebar()
		await settleMutations()

		expect(
			itemNamed(wrapper, t("sidebar.sections.top.inbox")).text(),
		).toContain("4")
	})

	it("marks the inbox row active while the notification sidebar is open", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar({ notificationSidebarOpen: true })

		expect(
			itemNamed(wrapper, t("sidebar.sections.top.inbox")).attributes(
				"data-active",
			),
		).toBe("true")
	})

	it("shows how many variables the page uses on the variables row", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar({
			variableUsage: { usedOnCurrentPage: 4, total: 8 },
		})

		expect(itemNamed(wrapper, t("sidebar.sections.top.variables")).text()).toBe(
			`${t("sidebar.sections.top.variables")}4`,
		)
	})

	it("explains the variable count in a tooltip", async ({ expect }) => {
		stubQueries()
		const wrapper = await mountSidebar({
			variableUsage: { usedOnCurrentPage: 4, total: 8 },
		})

		await itemNamed(wrapper, t("sidebar.sections.top.variables"))
			.get("[data-slot='tooltip-trigger']")
			.trigger("focus")
		await nextTick()

		expect(document.body.textContent).toContain(
			t("sidebar.sections.top.variables-usage", {
				"used-on-current-page": 4,
				total: 8,
			}),
		)
	})

	it("hides the variable count while the page uses none", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar({
			variableUsage: { usedOnCurrentPage: 0, total: 8 },
		})

		expect(itemNamed(wrapper, t("sidebar.sections.top.variables")).text()).toBe(
			t("sidebar.sections.top.variables"),
		)
	})

	it("marks the variables row active while the variables panel is open", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar({ variableSidebarOpen: true })

		expect(
			itemNamed(wrapper, t("sidebar.sections.top.variables")).attributes(
				"data-active",
			),
		).toBe("true")
	})

	it("lists the workspace pages under their own heading", async ({
		expect,
	}) => {
		stubQueries({ tree: [treeElement()] })

		const wrapper = await mountSidebar()
		await settleMutations()

		expect(wrapper.text()).toContain(
			t("sidebar.sections.main-workspace.heading"),
		)
		expect(wrapper.text()).toContain("Runbook")
	})

	it("shows a placeholder row when the workspace has no pages", async ({
		expect,
	}) => {
		stubQueries()

		const wrapper = await mountSidebar()
		await settleMutations()

		expect(wrapper.text()).toContain(
			t("sidebar.sections.main-workspace.heading-action-title"),
		)
	})

	it("asks to toggle the search modal from the search row", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar()
		await itemNamed(wrapper, t("sidebar.sections.top.search-button")).trigger(
			"click",
		)

		expect(sidebar(wrapper).emitted("toggle-search")).toHaveLength(1)
	})

	it("asks to toggle the notification sidebar from the inbox row", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar()
		await itemNamed(wrapper, t("sidebar.sections.top.inbox")).trigger("click")

		expect(sidebar(wrapper).emitted("toggle-notifications")).toHaveLength(1)
	})

	it("ignores clicks on the variables row while its variables are being edited", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar({
			variableSidebarOpen: true,
			variableEditing: true,
		})

		expect(
			itemNamed(wrapper, t("sidebar.sections.top.variables")).classes(),
		).toContain("pointer-events-none")
	})

	it("asks to toggle the variables panel from the variables row", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar()
		await itemNamed(wrapper, t("sidebar.sections.top.variables")).trigger(
			"click",
		)

		expect(sidebar(wrapper).emitted("toggle-variables")).toHaveLength(1)
		expect(sidebar(wrapper).emitted("toggle-notifications")).toBeUndefined()
	})

	it("asks to create a page from the workspace heading action", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar()
		await wrapper.get("[data-sidebar='group-action']").trigger("click")

		expect(sidebar(wrapper).emitted("create-document")).toEqual([[null]])
	})

	it("asks to create a page from the workspace header", async ({ expect }) => {
		stubQueries()
		const wrapper = await mountSidebar()

		emitFrom(wrapper, "AppSidebarHeader", "create-new-item")
		await nextTick()

		expect(sidebar(wrapper).emitted("create-document")).toEqual([[null]])
	})

	it("asks to create a page from the new page shortcut", async ({ expect }) => {
		stubQueries()
		const wrapper = await mountSidebar()
		await pressNewPageShortcut()

		expect(sidebar(wrapper).emitted("create-document")).toEqual([[null]])
	})

	it("asks to toggle the settings from the workspace header", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar()

		emitFrom(wrapper, "AppSidebarHeader", "open-settings")
		await nextTick()

		expect(sidebar(wrapper).emitted("toggle-settings")).toHaveLength(1)
	})

	it("asks to open the import dialog from the workspace header", async ({
		expect,
	}) => {
		stubQueries()
		const wrapper = await mountSidebar()

		emitFrom(wrapper, "AppSidebarHeader", "open-import")
		await nextTick()

		expect(sidebar(wrapper).emitted("open-import")).toHaveLength(1)
	})

	it("sends the user to the login page after signing out", async ({
		expect,
	}) => {
		stubQueries()
		mockAuthEndpoint("sign-out", () => ({ success: true }))
		const wrapper = await mountSidebar()

		emitFrom(wrapper, "AppSidebarHeader", "log-out")
		await settleMutations()

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith({ name: "login" })
		expect(toast.custom).toHaveBeenCalledTimes(0)
	})

	it("warns and stays put when signing out fails", async ({ expect }) => {
		stubQueries()
		mockAuthEndpoint("sign-out", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSidebar()

		emitFrom(wrapper, "AppSidebarHeader", "log-out")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
		expect(navigateToMock).toHaveBeenCalledTimes(0)
	})

	it("announces that every section has loaded", async ({ expect }) => {
		stubQueries()

		const wrapper = await mountSidebar()
		await settleMutations()

		expect(sidebar(wrapper).emitted("initial-load-complete")).toHaveLength(1)
	})

	it("announces that every section has loaded with every tag hidden", async ({
		expect,
	}) => {
		// a reload hands the cache its answers before the sidebar is built,
		// so the tags section is there from the first render — and with the
		// last visible tag hidden it has no rows to report
		stubQueries()
		seedQueryData(["documents", "tree"], [treeElement()])
		seedQueryData(
			["tags", "tree"],
			[{ ...tagElement(TAG_A, "Production", "green"), hidden: true }],
		)

		const wrapper = await mountSidebar()
		await settleMutations()

		expect(sidebar(wrapper).emitted("initial-load-complete")).toHaveLength(1)
	})

	describe("next steps", { concurrent: false }, () => {
		it("invites the user to add team members while alone", async ({
			expect,
		}) => {
			stubQueries()

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).toContain(
				t("sidebar.sections.next-steps.items.invite-team-members"),
			)
		})

		it("drops the invite row once the workspace has more members", async ({
			expect,
		}) => {
			seedAuthOrganization({
				id: "org-1",
				name: "Acme Corp",
				members: [
					{ id: "m1", userId: "u1", user: { name: "Ada" } },
					{ id: "m2", userId: "u2", user: { name: "Linus" } },
				],
				invitations: [],
			})
			stubQueries()

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).not.toContain(
				t("sidebar.sections.next-steps.items.invite-team-members"),
			)
		})

		it("opens the member settings from the invite row", async ({ expect }) => {
			stubQueries()
			const wrapper = await mountSidebar()
			await settleMutations()
			await itemNamed(
				wrapper,
				t("sidebar.sections.next-steps.items.invite-team-members"),
			).trigger("click")

			expect(sidebar(wrapper).emitted("open-settings")).toEqual([
				["org-members"],
			])
		})

		it("offers the github integration while it is unconnected", async ({
			expect,
		}) => {
			stubQueries({ gitHub: { connected: false, configured: true } })

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).toContain(
				t("sidebar.sections.next-steps.items.connect-github"),
			)
		})

		it("hides the github integration on a deployment without it", async ({
			expect,
		}) => {
			stubQueries({})
			seedCapabilities({ github: false })

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).not.toContain(
				t("sidebar.sections.next-steps.items.connect-github"),
			)
		})

		it("offers the slack integration while it is unconnected", async ({
			expect,
		}) => {
			stubQueries({ slack: { connected: false, configured: true } })

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).toContain(
				t("sidebar.sections.next-steps.items.connect-slack"),
			)
		})

		it("hides the slack integration on a deployment without it", async ({
			expect,
		}) => {
			stubQueries({})
			seedCapabilities({ slack: false })

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).not.toContain(
				t("sidebar.sections.next-steps.items.connect-slack"),
			)
		})

		it("hides the whole section once there is nothing left to do", async ({
			expect,
		}) => {
			seedAuthOrganization({
				id: "org-1",
				name: "Acme Corp",
				members: [
					{ id: "m1", userId: "u1", user: { name: "Ada" } },
					{ id: "m2", userId: "u2", user: { name: "Linus" } },
				],
				invitations: [],
			})
			stubQueries()

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).not.toContain(
				t("sidebar.sections.next-steps.heading"),
			)
		})

		it("opens the github install page in the browser", async ({ expect }) => {
			stubQueries({ gitHub: { connected: false, configured: true } })
			mockEndpoint("GET", "/api/github/install", () => ({
				url: "https://github.test/install",
			}))
			const open = vi.fn()
			vi.stubGlobal("open", open)
			const wrapper = await mountSidebar()
			await settleMutations()

			await itemNamed(
				wrapper,
				t("sidebar.sections.next-steps.items.connect-github"),
			).trigger("click")
			await settleMutations()

			expect(open).toHaveBeenCalledExactlyOnceWith(
				"https://github.test/install",
				"_blank",
				"noopener",
			)
		})

		it("warns when the github install url cannot be fetched", async ({
			expect,
		}) => {
			stubQueries({ gitHub: { connected: false, configured: true } })
			mockEndpoint("GET", "/api/github/install", () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			await itemNamed(
				wrapper,
				t("sidebar.sections.next-steps.items.connect-github"),
			).trigger("click")
			await settleMutations()

			expect(toast.custom).toHaveBeenCalledTimes(1)
		})

		it.for([
			{
				name: "github",
				endpoint: "/api/github/install",
				queries: () => ({ gitHub: { connected: false, configured: true } }),
			},
			{
				name: "slack",
				endpoint: "/api/slack/install",
				queries: () => ({ slack: { connected: false, configured: true } }),
			},
		])(
			"shows only the access denied toast for a refused $name install",
			async ({ name, endpoint, queries }, { expect }) => {
				stubQueries(queries())
				mockEndpoint("GET", endpoint, (_call, event) => refuseForRole(event))
				const wrapper = await mountSidebar()
				await settleMutations()

				await itemNamed(
					wrapper,
					t(`sidebar.sections.next-steps.items.connect-${name}`),
				).trigger("click")
				await settleMutations()

				expect(raisedToasts()).toMatchObject([
					{ type: "error", title: t("general.errors.role-not-allowed") },
				])
			},
		)

		it("keeps the integrations out of the next steps of a member who is not an owner", async ({
			expect,
		}) => {
			seedAuthSession({ id: "u1" })
			seedAuthOrganization({
				id: "org-1",
				name: "Acme Corp",
				members: [
					{ id: "m1", userId: "u1", role: "member", user: { name: "Ada" } },
					{ id: "m2", userId: "u2", role: "owner", user: { name: "Linus" } },
				],
				invitations: [],
			})
			stubQueries({
				gitHub: { connected: false, configured: true },
				slack: { connected: false, configured: true },
			})

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).not.toContain(
				t("sidebar.sections.next-steps.heading"),
			)
		})

		it("opens the slack install page in the browser", async ({ expect }) => {
			stubQueries({ slack: { connected: false, configured: true } })
			mockEndpoint("GET", "/api/slack/install", () => ({
				url: "https://slack.test/install",
			}))
			const open = vi.fn()
			vi.stubGlobal("open", open)
			const wrapper = await mountSidebar()
			await settleMutations()

			await itemNamed(
				wrapper,
				t("sidebar.sections.next-steps.items.connect-slack"),
			).trigger("click")
			await settleMutations()

			expect(open).toHaveBeenCalledExactlyOnceWith(
				"https://slack.test/install",
				"_blank",
				"noopener",
			)
		})

		it("warns when the slack install url cannot be fetched", async ({
			expect,
		}) => {
			stubQueries({ slack: { connected: false, configured: true } })
			mockEndpoint("GET", "/api/slack/install", () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			await itemNamed(
				wrapper,
				t("sidebar.sections.next-steps.items.connect-slack"),
			).trigger("click")
			await settleMutations()

			expect(toast.custom).toHaveBeenCalledTimes(1)
		})
	})

	// the section only renders once core answers with tags, so every test
	// in here supplies its own
	function seededTags() {
		return [
			tagElement(TAG_A, "Production", "green"),
			tagElement(TAG_B, "Staging", "orange"),
		]
	}

	describe("tags", { concurrent: false }, () => {
		it("lists the tags under their own heading", async ({ expect }) => {
			stubQueries({ tags: seededTags() })

			const wrapper = await mountSidebar()
			await settleMutations()

			expect(wrapper.text()).toContain(t("sidebar.sections.tags.heading"))
			expect(tagNames(wrapper).length).toBeGreaterThan(1)
		})

		it("marks every tag with its own colour", async ({ expect }) => {
			stubQueries({ tags: seededTags() })

			const wrapper = await mountSidebar()
			await settleMutations()
			const colors = tagRows(wrapper).map(
				(row) => row.find("span[style]").attributes("style") ?? "",
			)

			expect(colors.every((color) => color.includes("background-color"))).toBe(
				true,
			)
			expect(new Set(colors).size).toBe(colors.length)
		})

		it("lists the documents carrying a tag once it is opened", async ({
			expect,
		}) => {
			stubQueries({ tags: seededTags() })
			const wrapper = await mountSidebar()
			await settleMutations()
			const closed = tagRows(wrapper).length

			await at(
				at(tagRows(wrapper), 0).findAll("[data-sidebar='menu-action']"),
				1,
			).trigger("click")
			await nextTick()

			expect(tagRows(wrapper).length).toBeGreaterThan(closed)
		})

		it("reorders the tags without moving anything in the page tree", async ({
			expect,
		}) => {
			stubQueries({ tree: [treeElement()], tags: seededTags() })
			const tagCalls = mockEndpoint("PUT", "/api/tags/tree", () => ({}))
			const treeCalls = mockEndpoint("PUT", "/api/documents/tree", () => ({}))
			const wrapper = await mountSidebar()
			await settleMutations()
			const names = tagNames(wrapper)

			emitFromNth(
				wrapper,
				"SidebarNestedGroup",
				groupIndexShowing(wrapper, at(names, 0)),
				"update-location",
				{
					id: at(tagIds(wrapper), names.length - 1),
					parentId: null,
					insertBeforeId: at(tagIds(wrapper), 0),
				},
			)
			await settleMutations()

			// the move goes to the tag endpoint, resolved to the index the
			// dropped-on tag held, and the page tree is left alone
			expect(tagCalls).toHaveLength(1)
			expect(tagCalls[0]?.body).toEqual({ id: TAG_B, sortIndex: 0 })
			expect(treeCalls).toHaveLength(0)
			expect(toast.custom).toHaveBeenCalledTimes(0)
		})

		it("hides a tag from its options menu", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const calls = mockEndpoint(
				"PUT",
				`/api/tags/${TAG_A}/visibility`,
				() => ({}),
			)
			const wrapper = await mountSidebar()
			await settleMutations()

			await openRowMenu(wrapper, "Production")
			menuItem(t("sidebar.item-dropdown-menu-buttons.hide-tag")).click()
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ hidden: true })
		})

		it("opens a tag's edit menu from its options menu", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const calls = mockEndpoint("PUT", `/api/tags/${TAG_A}`, () => ({}))
			const wrapper = await mountSidebar()
			await settleMutations()
			await openRowMenu(wrapper, "Production")
			await openSubMenu(t("sidebar.item-dropdown-menu-buttons.edit-tag"))

			expect(wrapper.getComponent(TagEditMenu).props("tag")).toEqual(
				tagElement(TAG_A, "Production", "green"),
			)
			expect(calls).toHaveLength(0)
		})

		it("asks the page to delete a tag from its options menu", async ({
			expect,
		}) => {
			stubQueries({ tags: seededTags() })
			const calls = mockEndpoint("DELETE", `/api/tags/${TAG_A}`, () => ({}))
			const wrapper = await mountSidebar()
			await settleMutations()

			await openRowMenu(wrapper, "Production")
			menuItem(t("sidebar.item-dropdown-menu-buttons.delete-tag")).click()
			await settleMutations()

			// the modal outlives the sidebar's own drawer on a narrow screen,
			// so the page owns it and the deletion with it
			expect(sidebar(wrapper).emitted("delete-tag")).toEqual([
				[{ id: TAG_A, name: "Production" }],
			])
			expect(calls).toHaveLength(0)
		})

		// the tree lists a document under a tag by its default branch, so
		// that is the branch the row detaches
		it("detaches a document's default branch from the tag listing it", async ({
			expect,
		}) => {
			stubQueries({ tags: seededTags() })
			const calls = mockEndpoint(
				"DELETE",
				`/api/documents/${DOC_ID}/branches/${BRANCH_ID}/tags/${TAG_A}`,
				() => ({}),
			)
			const wrapper = await mountSidebar()
			await settleMutations()

			await openFirstTag(wrapper)
			await openRowMenu(wrapper, "Runbook")
			menuItem(t("sidebar.item-dropdown-menu-buttons.remove-tag")).click()
			await settleMutations()

			expect(calls).toHaveLength(1)
		})

		it("shows only the access denied toast for a refused detach", async ({
			expect,
		}) => {
			stubQueries({ tags: seededTags() })
			mockEndpoint(
				"DELETE",
				`/api/documents/${DOC_ID}/branches/${BRANCH_ID}/tags/${TAG_A}`,
				(_call, event) => refuseForRole(event),
			)
			const wrapper = await mountSidebar()
			await settleMutations()
			await openFirstTag(wrapper)
			await openRowMenu(wrapper, "Runbook")

			menuItem(t("sidebar.item-dropdown-menu-buttons.remove-tag")).click()
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("general.errors.role-not-allowed") },
			])
		})

		it("offers a tagged document only its detach action", async ({
			expect,
		}) => {
			stubQueries({ tags: seededTags() })
			const wrapper = await mountSidebar()
			await settleMutations()

			await openFirstTag(wrapper)
			await openRowMenu(wrapper, "Runbook")

			expect(openMenuRows()).toEqual([
				t("sidebar.item-dropdown-menu-buttons.remove-tag"),
			])
		})

		it("offers a tag its own three actions", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const wrapper = await mountSidebar()
			await settleMutations()
			await openRowMenu(wrapper, "Production")

			expect(openMenuRows()).toEqual([
				t("sidebar.item-dropdown-menu-buttons.edit-tag"),
				t("sidebar.item-dropdown-menu-buttons.hide-tag"),
				t("sidebar.item-dropdown-menu-buttons.delete-tag"),
			])
		})

		it("toggles a tag's visibility from the section heading", async ({
			expect,
		}) => {
			stubQueries({
				tags: [
					tagElement(TAG_A, "Production", "green"),
					{ ...tagElement(TAG_B, "Staging", "orange"), hidden: true },
				],
			})
			const calls = mockEndpoint(
				"PUT",
				`/api/tags/${TAG_B}/visibility`,
				() => ({}),
			)
			const wrapper = await mountSidebar()
			await settleMutations()

			// the section's own heading control, not a row's options menu
			await tagsGroup(wrapper)
				.get("[data-sidebar='group-action']")
				.trigger("click")
			menuItem("Staging").click()
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ hidden: false })
		})

		it("keeps the section while every tag is hidden", async ({ expect }) => {
			stubQueries({
				tags: [
					{ ...tagElement(TAG_A, "Production", "green"), hidden: true },
					{ ...tagElement(TAG_B, "Staging", "orange"), hidden: true },
				],
			})

			const wrapper = await mountSidebar()
			await settleMutations()

			// no rows are left, but the section says so and keeps the control
			// that brings one back
			expect(tagNames(wrapper)).toEqual([])
			expect(tagsGroup(wrapper).text()).toContain(
				t("sidebar.sections.tags.all-hidden"),
			)
			expect(
				tagsGroup(wrapper).find("[data-sidebar='group-action']").exists(),
			).toBe(true)
		})

		it("keeps a hidden tag out of the section", async ({ expect }) => {
			stubQueries({
				tags: [
					{ ...tagElement(TAG_A, "Production", "green"), hidden: true },
					tagElement(TAG_B, "Staging", "orange"),
				],
			})

			const wrapper = await mountSidebar()
			await settleMutations()

			const names = tagNames(wrapper)
			expect(names).toHaveLength(1)
			expect(at(names, 0)).toContain("Staging")
		})

		it("warns when a tag cannot be moved", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const wrapper = await mountSidebar()
			await settleMutations()
			const names = tagNames(wrapper)

			emitFromNth(
				wrapper,
				"SidebarNestedGroup",
				groupIndexShowing(wrapper, at(names, 0)),
				"update-location",
				{
					id: "nosuchtag00000000001",
					parentId: null,
					insertBeforeId: null,
				},
			)
			await settleMutations()

			expect(toast.custom).toHaveBeenCalledTimes(1)
			expect(tagNames(wrapper)).toEqual(names)
		})

		it("shows only the access denied toast for a refused tag move", async ({
			expect,
		}) => {
			stubQueries({ tags: seededTags() })
			mockEndpoint("PUT", "/api/tags/tree", (_call, event) =>
				refuseForRole(event),
			)
			const wrapper = await mountSidebar()
			await settleMutations()
			const names = tagNames(wrapper)

			emitFromNth(
				wrapper,
				"SidebarNestedGroup",
				groupIndexShowing(wrapper, at(names, 0)),
				"update-location",
				{
					id: at(tagIds(wrapper), names.length - 1),
					parentId: null,
					insertBeforeId: at(tagIds(wrapper), 0),
				},
			)
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("general.errors.role-not-allowed") },
			])
		})
	})

	describe("document roles", { concurrent: false }, () => {
		it("offers the reader of a top-level document only a copy of it", async ({
			expect,
		}) => {
			stubQueries({ tree: [{ ...treeElement(), role: "viewer" }] })
			const wrapper = await mountSidebar()
			await settleMutations()

			await openRowMenu(wrapper, "Runbook")

			expect(openMenuRows()).toEqual([
				t("sidebar.item-dropdown-menu-buttons.duplicate-page"),
			])
		})

		it("offers no copy of a document whose parent the reader cannot edit", async ({
			expect,
		}) => {
			seedPersistentState("sidebar-item-collapse", { [PARENT_ID]: 1 })
			stubQueries({
				tree: [
					{
						...treeElement(),
						id: PARENT_ID,
						documentName: "Handbook",
						role: "viewer",
						children: [{ ...treeElement(), role: "editor" }],
					},
				],
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			await openRowMenu(wrapper, "Runbook")

			expect(openMenuRows()).toEqual([
				t("sidebar.item-dropdown-menu-buttons.add-sub-page"),
				t("sidebar.item-dropdown-menu-buttons.delete-page"),
			])
		})

		it("opens the closest document below a hidden one and the rows above it", async ({
			expect,
		}) => {
			const hiddenChild = "hidden2".padEnd(20, "0")
			stubQueries({
				tree: [
					{
						...treeElement(),
						id: PARENT_ID,
						documentName: "Operations",
						defaultBranchId: null,
						role: "hidden",
						children: [
							{
								...treeElement(),
								id: hiddenChild,
								documentName: "Platform",
								defaultBranchId: null,
								role: "hidden",
								children: [treeElement()],
							},
						],
					},
				],
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			await itemNamed(wrapper, "Operations").trigger("click")

			expect
				.soft(navigateToMock)
				.toHaveBeenCalledExactlyOnceWith(`/Acme-Corp/Runbook-${DOC_ID}`)
			expect.soft(runInApp(() => useSidebarCollapseState()).value).toEqual({
				seeded: 1,
				[PARENT_ID]: 1,
				[hiddenChild]: 1,
			})
		})
	})

	describe("page moves", { concurrent: false }, () => {
		it("shows only the access denied toast for a refused move", async ({
			expect,
		}) => {
			stubQueries({ tree: [treeElement()] })
			mockEndpoint("PUT", "/api/documents/tree", (_call, event) =>
				refuseForRole(event),
			)
			const wrapper = await mountSidebar()
			await settleMutations()

			emitFromNth(
				wrapper,
				"SidebarNestedGroup",
				groupIndexShowing(wrapper, "Runbook"),
				"update-location",
				{ id: DOC_ID, parentId: null, insertBeforeId: null },
			)
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("general.errors.role-not-allowed") },
			])
		})

		it("explains a move refused because the document's access changed meanwhile", async ({
			expect,
		}) => {
			stubQueries({ tree: [treeElement()] })
			mockEndpoint("PUT", "/api/documents/tree", (_call, event) => {
				setResponseStatus(event, 409)

				return { code: "document_access.rules_changed" }
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			emitFromNth(
				wrapper,
				"SidebarNestedGroup",
				groupIndexShowing(wrapper, "Runbook"),
				"update-location",
				{ id: DOC_ID, parentId: null, insertBeforeId: null },
			)
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{
					type: "error",
					title: t("sidebar.errors.update-tree-failed"),
					description: t("sidebar.errors.move-rules-changed"),
				},
			])
		})

		it.for([
			{
				name: "explains that only an admin moves a document to the top level",
				role: "editor",
				target: null,
				expected: "sidebar.errors.move-to-top-level-not-allowed",
			},
			{
				name: "explains that only an admin moves a document under another one",
				role: "editor",
				target: "other",
				expected: "sidebar.errors.move-not-allowed",
			},
			{
				name: "explains that a document moves only under one the reader edits",
				role: "admin",
				target: "other",
				expected: "sidebar.errors.move-target-not-allowed",
			},
		] as const)("$name", async ({ role, target, expected }, { expect }) => {
			const otherId = "other".padEnd(20, "0")
			seedPersistentState("sidebar-item-collapse", { [PARENT_ID]: 1 })
			stubQueries({
				tree: [
					{
						...treeElement(),
						id: PARENT_ID,
						documentName: "Handbook",
						role: "editor",
						children: [{ ...treeElement(), role: role }],
					},
					{
						...treeElement(),
						id: otherId,
						documentName: "Other",
						role: "viewer",
					},
				],
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			const refusal = wrapper
				.findAllComponents({ name: "SidebarItem" })
				.map((elem) => elem.props("item") as SidebarItem)
				.find((item) => item.id === DOC_ID)
				?.moveRefusal?.(target === null ? null : otherId)

			expect(refusal).toBe(t(expected))
		})

		it("persists a move requested by the page tree", async ({ expect }) => {
			stubQueries({ tree: [treeElement()] })
			const calls = mockEndpoint("PUT", "/api/documents/tree", () => ({}))
			const wrapper = await mountSidebar()
			await settleMutations()

			emitFromNth(
				wrapper,
				"SidebarNestedGroup",
				groupIndexShowing(wrapper, "Runbook"),
				"update-location",
				{ id: DOC_ID, parentId: null, insertBeforeId: null },
			)
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect(toast.custom).toHaveBeenCalledTimes(0)
		})

		it("warns when the move cannot be persisted", async ({ expect }) => {
			stubQueries({ tree: [treeElement()] })
			mockEndpoint("PUT", "/api/documents/tree", () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			emitFromNth(
				wrapper,
				"SidebarNestedGroup",
				groupIndexShowing(wrapper, "Runbook"),
				"update-location",
				{ id: DOC_ID, parentId: null, insertBeforeId: null },
			)
			await settleMutations()

			expect(toast.custom).toHaveBeenCalledTimes(1)
		})

		it("passes a deletion request on to its parent", async ({ expect }) => {
			stubQueries({ tree: [treeElement()] })
			const wrapper = await mountSidebar()
			await settleMutations()

			await openRowMenu(wrapper, "Runbook")
			menuItem(t("sidebar.item-dropdown-menu-buttons.delete-page")).click()
			await nextTick()

			expect(sidebar(wrapper).emitted("delete-document")).toEqual([[DOC_ID]])
		})

		it("passes a duplication request on to its parent", async ({ expect }) => {
			stubQueries({ tree: [treeElement()] })
			const wrapper = await mountSidebar()
			await settleMutations()

			await openRowMenu(wrapper, "Runbook")
			menuItem(t("sidebar.item-dropdown-menu-buttons.duplicate-page")).click()
			await nextTick()

			expect(sidebar(wrapper).emitted("duplicate-document")).toEqual([[DOC_ID]])
		})

		it("asks for a sub page from the options menu", async ({ expect }) => {
			stubQueries({ tree: [treeElement()] })
			const wrapper = await mountSidebar()
			await settleMutations()

			await openRowMenu(wrapper, "Runbook")
			menuItem(t("sidebar.item-dropdown-menu-buttons.add-sub-page")).click()
			await nextTick()

			expect(sidebar(wrapper).emitted("create-document")).toEqual([[DOC_ID]])
		})
	})

	describe("for a member who is not an owner", { concurrent: false }, () => {
		beforeEach(() => {
			seedAuthSession({ id: "u1" })
			seedAuthOrganization({
				id: "org-1",
				name: "Acme Corp",
				members: [
					{ id: "m1", userId: "u1", role: "member", user: { name: "Ada" } },
					{ id: "m2", userId: "u2", role: "owner", user: { name: "Linus" } },
				],
				invitations: [],
			})
		})

		it("offers only the hide action on a tag", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const accessCalls = mockResourceManagers()
			const wrapper = await mountSidebar()
			await settleMutations()
			await openRowMenu(wrapper, "Production")

			expect
				.soft(openMenuRows())
				.toEqual([t("sidebar.item-dropdown-menu-buttons.hide-tag")])
			expect.soft(accessCalls).toHaveLength(1)
		})

		it("offers every action on a tag to a tag manager", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const accessCalls = mockResourceManagers(["tags"])
			const wrapper = await mountSidebar()
			await settleMutations()
			await openRowMenu(wrapper, "Production")

			expect
				.soft(openMenuRows())
				.toEqual([
					t("sidebar.item-dropdown-menu-buttons.edit-tag"),
					t("sidebar.item-dropdown-menu-buttons.hide-tag"),
					t("sidebar.item-dropdown-menu-buttons.delete-tag"),
				])
			expect.soft(accessCalls).toHaveLength(1)
		})

		it("keeps the tags in place", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const accessCalls = mockResourceManagers()

			const wrapper = await mountSidebar()
			await settleMutations()

			expect.soft(tagDraggability(wrapper)).toEqual([false, false])
			expect.soft(accessCalls).toHaveLength(1)
		})

		it("lets a tag manager move the tags", async ({ expect }) => {
			stubQueries({ tags: seededTags() })
			const accessCalls = mockResourceManagers(["tags"])

			const wrapper = await mountSidebar()
			await settleMutations()

			expect.soft(tagDraggability(wrapper)).toEqual([true, true])
			expect.soft(accessCalls).toHaveLength(1)
		})
	})

	describe("websocket updates", { concurrent: false }, () => {
		afterEach(() => {
			useWebSocketStateStore().state = null
			useEditorStore().activeDocumentId = null
		})

		it("refetches the variables when they change elsewhere", async ({
			expect,
		}) => {
			const subscribe = vi.fn().mockReturnValue(vi.fn())
			useWebSocketStateStore().state = { subscribe } as never
			const { variableCalls } = stubQueries()
			await mountSidebar()
			await settleMutations()
			const before = variableCalls.length

			const [, handler] = at(
				subscribe.mock.calls.filter(
					([topic]) => topic === WS_VARIABLES_CHANGE_TOPIC,
				),
				0,
			) as [string, () => void]
			handler()
			await settleMutations()

			expect(variableCalls.length).toBe(before + 1)
		})

		it.for([
			{
				name: "reads the cached rules of the open document again when its access changes",
				topic: () => makeWsDocumentAccessChangeTopic(DOC_ID),
			},
			{
				name: "reads the cached rules again when a workspace role changes",
				topic: () => WS_ACCESS_CHANGE_TOPIC,
			},
		])("$name", async ({ topic }, { expect }) => {
			const subscribe = vi.fn().mockReturnValue(vi.fn())
			useWebSocketStateStore().state = { subscribe } as never
			useEditorStore().activeDocumentId = DOC_ID
			stubQueries()
			const reads = mockEndpoint(
				"GET",
				`/api/documents/${DOC_ID}/access/rules`,
				() => ({
					sourceDocumentId: DOC_ID,
					inherited: false,
					everyone: "editor",
					grants: [],
					canManage: true,
				}),
			)
			await runInApp(() =>
				useDocumentAccessAPI().useFetchDocumentAccessRules(DOC_ID, true),
			).refresh()
			await mountSidebar()
			await settleMutations()
			const before = reads.length

			const [, handler] = at(
				subscribe.mock.calls.filter(([subscribed]) => subscribed === topic()),
				0,
			) as [string, () => void]
			handler()
			await settleMutations()

			expect(reads).toHaveLength(before + 1)
		})

		it("reads the cached rules of a document again when it opens", async ({
			expect,
		}) => {
			useWebSocketStateStore().state = {
				subscribe: vi.fn().mockReturnValue(vi.fn()),
			} as never
			stubQueries()
			const reads = mockEndpoint(
				"GET",
				`/api/documents/${DOC_ID}/access/rules`,
				() => ({
					sourceDocumentId: DOC_ID,
					inherited: false,
					everyone: "editor",
					grants: [],
					canManage: true,
				}),
			)
			await runInApp(() =>
				useDocumentAccessAPI().useFetchDocumentAccessRules(DOC_ID, true),
			).refresh()
			await mountSidebar()
			await settleMutations()
			const before = reads.length

			useEditorStore().activeDocumentId = DOC_ID
			await settleMutations()

			expect(reads).toHaveLength(before + 1)
		})

		it("reads no rules when it opens a document without cached ones", async ({
			expect,
		}) => {
			useWebSocketStateStore().state = {
				subscribe: vi.fn().mockReturnValue(vi.fn()),
			} as never
			stubQueries()
			const reads = mockEndpoint(
				"GET",
				`/api/documents/${DOC_ID}/access/rules`,
				() => null,
			)
			await mountSidebar()

			useEditorStore().activeDocumentId = DOC_ID
			await settleMutations()

			expect(reads).toHaveLength(0)
		})

		it("stops listening for variable changes when it goes away", async ({
			expect,
		}) => {
			const unsubscribe = vi.fn()
			const subscribe = vi.fn().mockReturnValue(unsubscribe)
			useWebSocketStateStore().state = { subscribe } as never
			stubQueries()
			const wrapper = await mountSidebar()
			wrapper.unmount()

			// one unsubscribe per topic
			expect(subscribe.mock.calls.map(([topic]) => topic as string)).toContain(
				WS_VARIABLES_CHANGE_TOPIC,
			)
			expect(unsubscribe).toHaveBeenCalledTimes(subscribe.mock.calls.length)
		})
	})

	describe("footer", { concurrent: false }, () => {
		it("stays out of the part of the sidebar that scrolls", async ({
			expect,
		}) => {
			stubQueries({ tree: [treeElement()] })
			const wrapper = await mountSidebar()
			await settleMutations()
			const scroller = wrapper.get("[data-slot='sidebar-content']")

			expect(scroller.find("[data-slot='sidebar-footer']").exists()).toBe(false)
			expect(wrapper.find("[data-slot='sidebar-footer']").exists()).toBe(true)
		})

		it("links to the documentation in a new tab", async ({ expect }) => {
			stubQueries()
			const wrapper = await mountSidebar()
			const link = at(footerRows(wrapper), 0)

			expect(link.text()).toContain(t("sidebar.footer.docs"))
			expect(link.attributes("href")).toBe(useRuntimeConfig().public.docsURL)
			expect(link.attributes("target")).toBe("_blank")
			expect(link.attributes("rel")).toBe("noopener noreferrer")
		})

		it("asks to toggle the shortcuts modal from the shortcuts row", async ({
			expect,
		}) => {
			stubQueries()
			const wrapper = await mountSidebar()
			const row = at(footerRows(wrapper), 1)

			expect(row.text()).toContain(t("sidebar.footer.shortcuts"))

			await row.trigger("click")

			expect(sidebar(wrapper).emitted("toggle-shortcuts")).toHaveLength(1)
		})

		it("carries a narrow label for a shrunken sidebar", async ({ expect }) => {
			stubQueries()
			const wrapper = await mountSidebar()
			// both labels sit in the dom and a container query picks between
			// them, which happy-dom does not evaluate
			const labels = at(footerRows(wrapper), 1)
				.findAll("span")
				.map((span) => span.text())

			expect(labels).toEqual([
				t("sidebar.footer.shortcuts"),
				t("sidebar.footer.shortcuts-narrow"),
			])
		})

		// the suite runs as a non-mac host, so the row prints the keys of the
		// "other" variant, one <kbd> each; a chord carries no connector word
		it("spells the shortcut out on the shortcuts row", async ({ expect }) => {
			stubQueries()
			const wrapper = await mountSidebar()
			const keys = at(footerRows(wrapper), 1)
				.findAll("kbd[data-slot='kbd-group'] kbd")
				.map((key) => key.text())

			expect(keys).toEqual(
				SHORTCUT_ACTIONS.toggleShortcuts.keyboardKey.other.split("+"),
			)
		})
	})

	describe("spotlights", { concurrent: false }, () => {
		beforeEach(() => {
			useRuntimeConfig().public.appVersion = "0.11.0"
			useRuntimeConfig().public.githubRepositoryURL =
				"https://github.com/oxynote/oxynote"
			runInApp(() =>
				usePersistentState<string>({
					key: "update-spotlight-collapsed-version",
					defaultValue: "",
					storage: { web: "local-storage" },
				}),
			).value = ""
		})

		afterEach(() => {
			useRuntimeConfig().public.appVersion = ""
			useRuntimeConfig().public.githubRepositoryURL = ""
		})

		it("shows the update card above the footer while the row stays folded", async ({
			expect,
		}) => {
			stubQueries({ release: RELEASE })
			const wrapper = await mountSidebar()
			await settleMutations()

			const card = spotlightFold(wrapper)
			const row = updateRowFold(wrapper)

			expect.soft(card.attributes("data-open")).toBeDefined()
			expect
				.soft(card.text())
				.toContain(t("sidebar.spotlight.update.title", { latest: "0.12.0" }))
			expect
				.soft(card.text())
				.toContain(t("sidebar.spotlight.update.text", { current: "0.11.0" }))
			expect.soft(card.get("a").attributes("href")).toBe(RELEASE.notesUrl)
			expect.soft(row.attributes("data-open")).toBeUndefined()
			expect.soft(row.attributes("inert")).toBeDefined()
		})

		it("folds the closed update card into a row that links the release notes", async ({
			expect,
		}) => {
			stubQueries({ release: RELEASE })
			const wrapper = await mountSidebar()
			await settleMutations()
			await spotlightCloseButton(wrapper).trigger("click")

			const card = spotlightFold(wrapper)
			const row = updateRowFold(wrapper)
			const link = row.get("a")

			expect.soft(card.attributes("data-open")).toBeUndefined()
			expect.soft(card.attributes("inert")).toBeDefined()
			expect.soft(row.attributes("data-open")).toBeDefined()
			expect.soft(row.attributes("inert")).toBeUndefined()
			expect.soft(link.text()).toContain(t("sidebar.spotlight.update.row"))
			expect.soft(link.text()).toContain("0.12.0")
			expect.soft(link.attributes("href")).toBe(RELEASE.notesUrl)
			expect.soft(link.attributes("target")).toBe("_blank")
		})

		it("dismisses the star card for good once its link is followed", async ({
			expect,
		}) => {
			const writes = mockEndpoint("PUT", "/api/users/spotlights", () => null)
			// core answers the refetch after the write with what it stored
			stubQueries({
				star: () =>
					writes.length ? SpotlightState.Dismissed : SpotlightState.Shown,
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			expect(spotlightFold(wrapper).text()).toContain(
				t("sidebar.spotlight.star.title"),
			)
			expect(spotlightFold(wrapper).get("a").attributes("href")).toBe(
				"https://github.com/oxynote/oxynote",
			)

			await spotlightFold(wrapper).get("a").trigger("click")
			await settleMutations()

			expect
				.soft(spotlightFold(wrapper).attributes("data-open"))
				.toBeUndefined()
			expect.soft(writes).toHaveLength(1)
			expect.soft(writes[0]?.body).toEqual({ star: SpotlightState.Dismissed })
			expect.soft(toast.custom).not.toHaveBeenCalled()
		})

		it("closes the star card without a warning when it cannot be dismissed", async ({
			expect,
		}) => {
			stubQueries({ star: () => SpotlightState.Shown })
			const writes = mockEndpoint("PUT", "/api/users/spotlights", () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountSidebar()
			await settleMutations()

			await spotlightCloseButton(wrapper).trigger("click")
			await settleMutations()

			expect
				.soft(spotlightFold(wrapper).attributes("data-open"))
				.toBeUndefined()
			expect.soft(writes).toHaveLength(1)
			expect.soft(toast.custom).not.toHaveBeenCalled()
		})
	})
})

// the shortcut listens on the window. In the test browser it is the
// non-mac one, and the period is matched by its key code.
async function pressNewPageShortcut() {
	window.dispatchEvent(new KeyboardEvent("keydown", { key: "Control" }))
	window.dispatchEvent(
		new KeyboardEvent("keydown", { key: ".", code: "Period" }),
	)
	await nextTick()
	window.dispatchEvent(new KeyboardEvent("keyup", { key: ".", code: "Period" }))
	window.dispatchEvent(new KeyboardEvent("keyup", { key: "Control" }))
}
