import { mountSuspended } from "@nuxt/test-utils/runtime"
import { enableAutoUnmount } from "@vue/test-utils"
import { setResponseHeader } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import BaseModal from "./BaseModal.vue"
import DataSourcesPage from "./data-sources/DataSourcesPage.vue"
import GeneralPage from "./general/GeneralPage.vue"
import McpPage from "./mcp/McpPage.vue"
import { makeMCPClient } from "./mcp/test-helpers"
import MembersPage from "./members/MembersPage.vue"
import ProfilePage from "./profile/ProfilePage.vue"
import TeamsPage from "./teams/TeamsPage.vue"
import {
	clearTeleportedOverlays,
	emitFrom,
	mockAuthEndpoint,
	mockAuthOrganization,
	seedAuthAccounts,
	seedAuthSession,
	seedCapabilities,
	stubViewportMatches,
	t,
	teleportedButton,
	WAIT_FOR_OPTIONS,
} from "../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

type SettingsTarget = "org-members" | "github" | "data-sources"

const DATA_SOURCE: DataSource = {
	id: "ds1".padEnd(20, "0"),
	name: "Prod metrics",
	type: DataSourceType.Prometheus,
	url: "http://prometheus.test",
	settings: {},
	status: DataSourceStatus.Success,
	createdAt: "2026-01-01T00:00:00Z",
	updatedAt: null,
}
const TEAM: AccessGroup = {
	id: "team1".padEnd(20, "0"),
	organizationId: "org-1",
	name: "Platform",
	image: null,
	userIds: [],
	createdAt: "2026-01-01T00:00:00Z",
	updatedAt: "2026-01-01T00:00:00Z",
}
const DEEP_LINKS: { target: SettingsTarget; expectedKey: string }[] = [
	{ target: "org-members", expectedKey: "settings.workspace.members-title" },
	{ target: "github", expectedKey: "settings.apps.title" },
	{ target: "data-sources", expectedKey: "settings.data-sources.title" },
]

// the dialog body is teleported into the shared <body> and the query cache
// is app-wide
describe("<BaseModal>", { concurrent: false }, () => {
	// a mounted modal keeps its queries active, and the cache cannot drop
	// an active query
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
		seedAuthAccounts(["credential"])
		mockAuthOrganization({
			id: "org-1",
			name: "Acme",
			slug: "acme-corp",
			logo: "",
			members: [],
			invitations: [],
		})
		seedQueryData(["github", "connected"], {
			connected: false,
			configured: true,
		})
		seedQueryData(["slack", "connected"], {
			connected: false,
			configured: true,
		})
		seedQueryData(["data-sources", "list"], [])
		mockEndpoint("GET", "/api/github", () => ({
			connected: false,
			configured: true,
		}))
		mockEndpoint("GET", "/api/slack", () => ({
			connected: false,
			configured: true,
		}))
		mockEndpoint("GET", "/api/data-sources", () => [])
	})

	afterEach(disposeMockEndpoints)

	it("stays closed while the model is false", async ({ expect }) => {
		await mountModal(false)

		expect(
			document.body.querySelector("[data-slot='dialog-content']"),
		).toBeNull()
	})

	it("passes a slug refresh from an action on to its parent", async ({
		expect,
	}) => {
		const wrapper = await mountModal()

		emitFrom(wrapper, "SettingsActionModal", "refresh-organization-slug")
		await nextTick()

		expect(wrapper.emitted("refresh-organization-slug")).toHaveLength(1)
	})

	describe("on a wide screen", { concurrent: false }, () => {
		beforeEach(() => {
			stubViewportMatches(true)
		})

		it("lists the page groups and their pages in order", async ({ expect }) => {
			await mountModal()

			expect(navEntries()).toEqual([
				t("settings.groups.account"),
				t("settings.profile.title"),
				t("settings.groups.workspace"),
				t("settings.workspace.general-title"),
				t("settings.workspace.members-title"),
				t("settings.teams.nav-label"),
				t("settings.groups.connections"),
				t("settings.data-sources.nav-label"),
				t("settings.mcp.title"),
				t("settings.apps.title"),
			])
		})

		it.for([{ app: "github" }, { app: "slack" }] as {
			app: "github" | "slack"
		}[])(
			"keeps the apps page while only $app is available",
			async ({ app }, { expect }) => {
				seedCapabilities({ github: app === "github", slack: app === "slack" })

				await mountModal()

				expect(navEntries()).toContain(t("settings.apps.title"))
			},
		)

		it("drops the apps page on a deployment with no apps", async ({
			expect,
		}) => {
			seedCapabilities({ github: false, slack: false })
			await mountModal()

			expect(navEntries()).not.toContain(t("settings.apps.title"))
		})

		it("drops the MCP page on a deployment without MCP", async ({ expect }) => {
			seedCapabilities({ mcp: false })
			await mountModal()

			expect(navEntries()).not.toContain(t("settings.mcp.title"))
		})

		it("names the dialog in the sidebar", async ({ expect }) => {
			await mountModal()

			expect(dialogTitle()?.textContent.trim()).toBe(t("settings.title"))
			expect(dialogTitle()?.closest("nav")).not.toBeNull()
		})

		it("shows the profile page when opened without a target", async ({
			expect,
		}) => {
			await mountModal()

			expect(pageHeadings()).toEqual([t("settings.profile.title")])
			expect(currentNavRows()).toEqual([t("settings.profile.title")])
		})

		it("shows and marks the page picked in the sidebar", async ({ expect }) => {
			await mountModal()

			navRow(t("settings.workspace.members-title")).click()
			await nextTick()

			expect(pageHeadings()).toEqual([t("settings.workspace.members-title")])
			expect(currentNavRows()).toEqual([t("settings.workspace.members-title")])
		})

		it.for(DEEP_LINKS)(
			"opens the page of the $target deep link",
			async ({ target, expectedKey }, { expect }) => {
				await mountModal(target)

				expect(pageHeadings()).toEqual([t(expectedKey)])
			},
		)

		it("falls back to the profile page when the deep-linked page is missing", async ({
			expect,
		}) => {
			seedCapabilities({ github: false, slack: false })
			await mountModal("github")

			expect(pageHeadings()).toEqual([t("settings.profile.title")])
			expect(currentNavRows()).toEqual([t("settings.profile.title")])
		})

		it("returns to the profile page when reopened after a deep link", async ({
			expect,
		}) => {
			const wrapper = await mountModal("org-members")
			await wrapper.setProps({ modelValue: false })
			await wrapper.setProps({ modelValue: true })

			expect(pageHeadings()).toEqual([t("settings.profile.title")])
		})

		it("returns to the profile page when reopened after a page was picked", async ({
			expect,
		}) => {
			const wrapper = await mountModal()
			navRow(t("settings.workspace.general-title")).click()
			await wrapper.setProps({ modelValue: false })
			await wrapper.setProps({ modelValue: true })

			expect(pageHeadings()).toEqual([t("settings.profile.title")])
		})

		it("saves a logo whose upload ends after another page was opened", async ({
			expect,
		}) => {
			const upload = Promise.withResolvers<undefined>()
			const updates = mockLogoUpload(upload.promise)
			await mountModal()
			navRow(t("settings.workspace.general-title")).click()
			await nextTick()
			pickLogo()
			navRow(t("settings.workspace.members-title")).click()
			await nextTick()
			upload.resolve(undefined)

			await vi.waitFor(() => {
				expect(updates).toHaveLength(1)
			}, WAIT_FOR_OPTIONS)
			expect(updates[0]?.body).toEqual({
				data: { logo: "https://cdn.test/logo.png" },
				organizationId: "org-1",
			})
			// the confirmation lands after the refetch that follows the update;
			// leaving it in flight would spill into the next test
			await vi.waitFor(() => {
				expect(toast.custom).toHaveBeenCalledTimes(1)
			}, WAIT_FOR_OPTIONS)
		})

		it("closes when the close button is pressed", async ({ expect }) => {
			const wrapper = await mountModal()

			teleportedButton(t("general.modal-close-screen-reader-hint")).click()
			await nextTick()

			expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false])
		})

		it.for([
			{
				event: "email-change",
				expectedKey: "settings.action-modals.email-change.title",
			},
			{
				event: "password-change",
				expectedKey: "settings.action-modals.password-change.title",
			},
			{
				event: "account-deletion",
				expectedKey: "settings.action-modals.account-deletion.title",
			},
		])(
			"opens the $event action from the profile page",
			async ({ event, expectedKey }, { expect }) => {
				const wrapper = await mountModal()

				emitFrom(wrapper, ProfilePage, event)
				await nextTick()

				expect(dialogText()).toContain(t(expectedKey))
			},
		)

		it("opens the url-change action from the general page", async ({
			expect,
		}) => {
			const wrapper = await mountModal()
			navRow(t("settings.workspace.general-title")).click()
			await nextTick()

			emitFrom(wrapper, GeneralPage, "url-change")
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.workspace-url-change.title"),
			)
		})

		it("opens the invitation action from the members page", async ({
			expect,
		}) => {
			const wrapper = await mountModal("org-members")

			emitFrom(wrapper, MembersPage, "invitation")
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.workspace-invitation.title"),
			)
		})

		it("opens the member removal action with the picked member", async ({
			expect,
		}) => {
			const wrapper = await mountModal("org-members")

			emitFrom(wrapper, MembersPage, "member-removal", {
				id: "member-1",
				organizationId: "org-1",
				userId: "u2",
				role: "member",
				user: { name: "Linus", email: "linus@oxynote.test" },
			})
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.workspace-member-removal.title"),
			)
			expect(dialogText()).toContain("Linus")
		})

		it("opens the data source creation action for the picked type", async ({
			expect,
		}) => {
			const wrapper = await mountModal("data-sources")

			emitFrom(
				wrapper,
				DataSourcesPage,
				"data-source-creation",
				DataSourceType.MySQL,
			)
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.data-source-upsert.title.creation.mysql"),
			)
		})

		it("opens the data source update action for the picked data source", async ({
			expect,
		}) => {
			const wrapper = await mountModal("data-sources")

			emitFrom(wrapper, DataSourcesPage, "data-source-update", DATA_SOURCE)
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.data-source-upsert.title.update.prometheus"),
			)
		})

		it("opens the data source removal action for the picked data source", async ({
			expect,
		}) => {
			const wrapper = await mountModal("data-sources")

			emitFrom(wrapper, DataSourcesPage, "data-source-removal", DATA_SOURCE)
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.data-source-removal.title.prometheus"),
			)
		})

		it.for(["mcp-client-update", "mcp-client-removal"])(
			"opens the %s action for the picked client",
			async (action, { expect }) => {
				seedQueryData(["mcp", "clients"], [])
				seedQueryData(["mcp", "tools"], [])
				const wrapper = await mountModal()
				navRow(t("settings.mcp.title")).click()
				await nextTick()

				emitFrom(wrapper, McpPage, action, makeMCPClient())
				await nextTick()

				expect(dialogText()).toContain(
					t(`settings.action-modals.${action}.title`),
				)
			},
		)

		it("opens the team creation action from the teams page", async ({
			expect,
		}) => {
			const wrapper = await mountModal()
			navRow(t("settings.teams.nav-label")).click()
			await nextTick()

			emitFrom(wrapper, TeamsPage, "team-creation")
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.team-creation.title"),
			)
		})

		it("opens the team deletion action for the picked team", async ({
			expect,
		}) => {
			const wrapper = await mountModal()
			navRow(t("settings.teams.nav-label")).click()
			await nextTick()

			emitFrom(wrapper, TeamsPage, "team-deletion", TEAM)
			await nextTick()

			expect(dialogText()).toContain(
				t("settings.action-modals.team-deletion.title"),
			)
			expect(dialogText()).toContain("Platform")
		})
	})

	describe("on a narrow screen", { concurrent: false }, () => {
		beforeEach(() => {
			stubViewportMatches(false)
		})

		it("shows the page list alone when opened without a target", async ({
			expect,
		}) => {
			await mountModal()

			expect(dialogTitle()?.textContent.trim()).toBe(t("settings.title"))
			expect(navEntries()).toEqual([
				t("settings.groups.account"),
				t("settings.profile.title"),
				t("settings.groups.workspace"),
				t("settings.workspace.general-title"),
				t("settings.workspace.members-title"),
				t("settings.teams.nav-label"),
				t("settings.groups.connections"),
				t("settings.data-sources.nav-label"),
				t("settings.mcp.title"),
				t("settings.apps.title"),
			])
			expect(pageHeadings()).toEqual([])
			expect(pageList()?.hasAttribute("inert")).toBe(false)
		})

		it("opens the page picked in the list", async ({ expect }) => {
			await mountModal()

			navRow(t("settings.workspace.general-title")).click()
			await nextTick()

			expect(pageHeadings()).toEqual([t("settings.workspace.general-title")])
			expect(pageList()?.hasAttribute("inert")).toBe(true)
		})

		it("returns to the page list when the back button is pressed", async ({
			expect,
		}) => {
			await mountModal()
			navRow(t("settings.workspace.general-title")).click()
			await nextTick()

			teleportedButton(t("settings.back-button-screen-reader-hint")).click()
			await nextTick()

			expect(pageHeadings()).toEqual([])
			expect(pageList()?.hasAttribute("inert")).toBe(false)
		})

		it("moves focus off the hidden page list when a page is picked", async ({
			expect,
		}) => {
			await mountModal()
			const row = navRow(t("settings.workspace.general-title"))
			row.focus()

			row.click()
			await nextTick()

			expect(document.activeElement).toBe(pageList()?.parentElement)
		})

		it("returns focus to the picked row when the back button is pressed", async ({
			expect,
		}) => {
			await mountModal()
			const row = navRow(t("settings.workspace.general-title"))
			row.focus()
			row.click()
			await nextTick()

			teleportedButton(t("settings.back-button-screen-reader-hint")).click()
			await nextTick()

			expect(document.activeElement).toBe(row)
		})

		it("saves a logo whose upload ends after the user went back", async ({
			expect,
		}) => {
			const upload = Promise.withResolvers<undefined>()
			const updates = mockLogoUpload(upload.promise)
			await mountModal()
			navRow(t("settings.workspace.general-title")).click()
			await nextTick()
			pickLogo()
			teleportedButton(t("settings.back-button-screen-reader-hint")).click()
			await nextTick()
			upload.resolve(undefined)

			await vi.waitFor(() => {
				expect(updates).toHaveLength(1)
			}, WAIT_FOR_OPTIONS)
			expect(updates[0]?.body).toEqual({
				data: { logo: "https://cdn.test/logo.png" },
				organizationId: "org-1",
			})
			// the confirmation lands after the refetch that follows the update;
			// leaving it in flight would spill into the next test
			await vi.waitFor(() => {
				expect(toast.custom).toHaveBeenCalledTimes(1)
			}, WAIT_FOR_OPTIONS)
		})

		it.for(DEEP_LINKS)(
			"opens the page of the $target deep link",
			async ({ target, expectedKey }, { expect }) => {
				await mountModal(target)

				expect(pageHeadings()).toEqual([t(expectedKey)])
			},
		)

		it("focuses the first page row when going back after a deep link", async ({
			expect,
		}) => {
			await mountModal("org-members")

			teleportedButton(t("settings.back-button-screen-reader-hint")).click()
			await nextTick()

			expect(document.activeElement).toBe(navRow(t("settings.profile.title")))
		})

		it("falls back to the page list when the deep-linked page is missing", async ({
			expect,
		}) => {
			seedCapabilities({ github: false, slack: false })
			await mountModal("github")

			expect(pageHeadings()).toEqual([])
		})

		it("returns to the page list when reopened after a deep link", async ({
			expect,
		}) => {
			const wrapper = await mountModal("org-members")
			await wrapper.setProps({ modelValue: false })
			await wrapper.setProps({ modelValue: true })

			expect(pageHeadings()).toEqual([])
		})

		it.for([
			{ name: "the page list", input: true },
			{ name: "an open page", input: "org-members" },
		] as { name: string; input: true | SettingsTarget }[])(
			"closes from $name when the close button is pressed",
			async ({ input }, { expect }) => {
				const wrapper = await mountModal(input)

				teleportedButton(t("general.modal-close-screen-reader-hint")).click()
				await nextTick()

				expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([false])
			},
		)
	})
})

function mountModal(open: boolean | SettingsTarget = true) {
	return mountSuspended(BaseModal, { props: { modelValue: open } })
}

// the settings modal and the action modal it hosts are two separate
// dialogs, each teleported into <body> in whichever order they mounted
function dialogText() {
	return Array.from(
		document.body.querySelectorAll("[data-slot='dialog-content']"),
	)
		.map((dialog) => dialog.textContent)
		.join("")
}

function dialogTitle() {
	return document.body.querySelector("[data-slot='dialog-title']")
}

// the group titles and page rows of the sidebar or the page list, in
// document order
function navEntries() {
	return Array.from(
		document.body.querySelectorAll<HTMLElement>(
			"nav [data-slot='sidebar-group-label'], nav h3, nav button",
		),
	).map((entry) => entry.textContent.trim())
}

function navRow(title: string) {
	const row = Array.from(
		document.body.querySelectorAll<HTMLButtonElement>("nav button"),
	).find((button) => button.textContent.trim() === title)
	if (!row) {
		throw new Error(`no page row rendering "${title}"`)
	}

	return row
}

function currentNavRows() {
	return Array.from(
		document.body.querySelectorAll<HTMLElement>("nav [aria-current='page']"),
	).map((row) => row.textContent.trim())
}

// the dialog title is an h2 as well, so it is left out
function pageHeadings() {
	return Array.from(
		document.body.querySelectorAll<HTMLElement>(
			"h2:not([data-slot='dialog-title'])",
		),
	).map((heading) => heading.textContent.trim())
}

function pageList() {
	return document.body.querySelector("nav")?.parentElement
}

// the upload stays in flight until the given promise settles
function mockLogoUpload(finished: Promise<undefined>) {
	mockEndpoint("PUT", "/api/organizations/logo", async (_call, event) => {
		await finished
		// the composable reads the stored url off the location header
		setResponseHeader(event, "location", "https://cdn.test/logo.png")

		return null
	})

	return mockAuthEndpoint("organization/update", () => ({ id: "org-1" }))
}

function pickLogo() {
	const input =
		document.body.querySelector<HTMLInputElement>("input[type='file']")
	if (!input) {
		throw new Error("no logo file input")
	}

	const file = new File(["logo"], "logo.png", { type: "image/png" })
	Object.defineProperty(input, "files", { value: [file] })
	input.dispatchEvent(new Event("change"))
}
