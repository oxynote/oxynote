import { mountSuspended } from "@nuxt/test-utils/runtime"
import type { DOMWrapper } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	runInApp,
	seedQueryData,
} from "~/composables/api/test-helpers"
import TeamsPage from "./TeamsPage.vue"
import {
	at,
	findButtonByText,
	mockAuthOrganization,
	mockResourceManagers,
	seedAuthSession,
	settleMutations,
	stubViewportMatches,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const PLATFORM: AccessGroup = {
	id: "team1".padEnd(20, "0"),
	organizationId: "org-1",
	name: "Platform",
	image: null,
	userIds: ["u1", "u2", "u3", "u4", "u5"],
	createdAt: "2026-11-14T00:00:00Z",
	updatedAt: "2026-11-14T00:00:00Z",
}
const ON_CALL: AccessGroup = {
	...PLATFORM,
	id: "team2".padEnd(20, "0"),
	name: "On-call",
	userIds: ["u2"],
	createdAt: "2026-12-02T00:00:00Z",
}

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares, and the viewport is a global stub
describe("<TeamsPage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		stubViewportMatches(true)
		seedWorkspace("owner")
		mockResourceManagers()
	})

	afterEach(disposeMockEndpoints)

	it("says there are no teams yet", async ({ expect }) => {
		const calls = mockEndpoint("GET", "/api/access-groups", () => [])
		const wrapper = await mountPage()

		expect(calls).toHaveLength(1)
		expect.soft(wrapper.text()).toContain(t("settings.teams.empty-title"))
		expect.soft(wrapper.text()).toContain(t("settings.teams.empty-description"))
		expect.soft(countPill(wrapper)).toBe("0")
		expect.soft(teamRows(wrapper)).toHaveLength(0)
	})

	it("counts the teams in the list's label", async ({ expect }) => {
		mockTeams()
		const wrapper = await mountPage()

		expect(countPill(wrapper)).toBe("2")
		expect.soft(wrapper.text()).not.toContain(t("settings.teams.empty-title"))
	})

	it("shows each team's name, size, first four people's pictures and creation date", async ({
		expect,
	}) => {
		mockTeams()
		const wrapper = await mountPage()
		const rows = teamRows(wrapper)

		expect(rows).toHaveLength(2)
		const platform = at(rows, 0)
		expect.soft(platform.text()).toContain(PLATFORM.name)
		expect
			.soft(platform.text())
			.toContain(t("settings.teams.people-count", { count: 5 }))
		expect.soft(platform.findAll("li")).toHaveLength(4)
		expect
			.soft(platform.text())
			.toContain(t("settings.teams.more-people", { count: 1 }))
		expect.soft(platform.text()).toContain(t("settings.teams.created-label"))
		expect.soft(platform.text()).toContain(formatDate(PLATFORM.createdAt))
		const onCall = at(rows, 1)
		expect
			.soft(onCall.text())
			.toContain(t("settings.teams.people-count", { count: 1 }))
		expect.soft(onCall.findAll("li")).toHaveLength(1)
		expect
			.soft(onCall.text())
			.not.toContain(t("settings.teams.more-people", { count: 0 }))
	})

	it("leaves out people who left the workspace when it shows and counts a team", async ({
		expect,
	}) => {
		mockEndpoint("GET", "/api/access-groups", () => [
			{ ...PLATFORM, userIds: ["gone", ...PLATFORM.userIds] },
		])
		const wrapper = await mountPage()
		const rows = teamRows(wrapper)

		expect(rows).toHaveLength(1)
		const platform = at(rows, 0)
		expect
			.soft(platform.text())
			.toContain(t("settings.teams.people-count", { count: 5 }))
		expect.soft(platform.findAll("li")).toHaveLength(4)
		expect
			.soft(platform.text())
			.toContain(t("settings.teams.more-people", { count: 1 }))
	})

	it("leaves the pictures and the date out of a row on a narrow screen", async ({
		expect,
	}) => {
		stubViewportMatches(false)
		mockTeams()
		const wrapper = await mountPage()
		const platform = at(teamRows(wrapper), 0)

		expect(platform.text()).toContain(PLATFORM.name)
		expect.soft(platform.findAll("li")).toHaveLength(0)
		expect
			.soft(platform.text())
			.not.toContain(t("settings.teams.created-label"))
	})

	it("asks for a new team from the page header on a wide screen", async ({
		expect,
	}) => {
		mockTeams()
		const wrapper = await mountPage()
		const buttons = newTeamButtons(wrapper)
		expect(buttons).toHaveLength(1)
		// the page header stays above the scrolling body
		expect(
			wrapper.get(".overflow-y-auto").element.contains(at(buttons, 0).element),
		).toBe(false)

		await at(buttons, 0).trigger("click")

		expect(wrapper.emitted("team-creation")).toHaveLength(1)
	})

	it("asks for a new team from beside the list label on a narrow screen", async ({
		expect,
	}) => {
		stubViewportMatches(false)
		mockTeams()
		const wrapper = await mountPage()
		const buttons = newTeamButtons(wrapper)
		expect(buttons).toHaveLength(1)
		expect(
			wrapper.get("h3").element.parentElement?.contains(at(buttons, 0).element),
		).toBe(true)

		await at(buttons, 0).trigger("click")

		expect(wrapper.emitted("team-creation")).toHaveLength(1)
	})

	it.for([
		{ name: "on a wide screen", wide: true },
		{ name: "on a narrow screen", wide: false },
	])("offers no new team to a member $name", async ({ wide }, { expect }) => {
		stubViewportMatches(wide)
		seedWorkspace("member")
		mockTeams()
		const wrapper = await mountPage()

		expect(newTeamButtons(wrapper)).toHaveLength(0)
		expect.soft(teamRows(wrapper)).toHaveLength(2)
	})

	it("opens a team's page from its row", async ({ expect }) => {
		mockTeams()
		const wrapper = await mountPage()

		await at(teamRows(wrapper), 0).trigger("click")

		expect(headings(wrapper)).toEqual([
			t("settings.teams.title"),
			PLATFORM.name,
		])
		expect.soft(wrapper.emitted("back")).toBeUndefined()
	})

	it("returns to the list from the team page's back link", async ({
		expect,
	}) => {
		mockTeams()
		const wrapper = await mountPage()
		await at(teamRows(wrapper), 0).trigger("click")

		await findButtonByText(wrapper, t("settings.teams.back-button")).trigger(
			"click",
		)

		expect(headings(wrapper)).toEqual([t("settings.teams.title")])
		expect.soft(wrapper.emitted("back")).toBeUndefined()
	})

	it("closes a team's page when the team leaves the list", async ({
		expect,
	}) => {
		mockTeams()
		const wrapper = await mountPage()
		await at(teamRows(wrapper), 0).trigger("click")

		seedQueryData(["access", "groups"], [ON_CALL])
		await nextTick()

		expect(headings(wrapper)).toEqual([t("settings.teams.title")])
	})

	it("passes on a request to delete the open team", async ({ expect }) => {
		mockTeams()
		const wrapper = await mountPage()
		await at(teamRows(wrapper), 0).trigger("click")

		await findButtonByText(
			wrapper,
			t("settings.teams.deletion-button"),
		).trigger("click")

		expect(wrapper.emitted("team-deletion")).toEqual([[PLATFORM]])
		expect.soft(wrapper.emitted("team-creation")).toBeUndefined()
	})
})

// the signed-in user is ada. Her role decides what the page lets her change.
function seedWorkspace(role: "owner" | "member") {
	seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
	mockAuthOrganization({
		id: "org-1",
		name: "Acme",
		slug: "acme",
		logo: "",
		members: [
			member("u1", "ada", role),
			member("u2", "jonas"),
			member("u3", "lena"),
			member("u4", "mara"),
			member("u5", "tomas"),
		],
		invitations: [],
	})
}

function member(id: string, name: string, role = "member") {
	return {
		id: `member-${id}`,
		organizationId: "org-1",
		userId: id,
		role: role,
		createdAt: "2026-01-01T00:00:00Z",
		user: { name: name, email: `${name}@oxynote.test`, image: "" },
	}
}

function mockTeams() {
	return mockEndpoint("GET", "/api/access-groups", () => [PLATFORM, ON_CALL])
}

async function mountPage() {
	const wrapper = await mountSuspended(TeamsPage)
	// the team list loads after the mount
	await settleMutations()

	return wrapper
}

type Wrapper = Awaited<ReturnType<typeof mountPage>>

function formatDate(date: string) {
	return runInApp(() => useNuxtApp().$i18n.d(new Date(date), "short"))
}

function countPill(wrapper: Wrapper) {
	return wrapper.get("h3 span").text()
}

// each team is one button that opens its page, found by the size it shows
function teamRows(wrapper: Wrapper) {
	return wrapper
		.findAll("button")
		.filter((button: DOMWrapper<HTMLButtonElement>) =>
			button.find(".text-muted-foreground.truncate").exists(),
		)
}

function newTeamButtons(wrapper: Wrapper) {
	const text = t("settings.teams.new-button")

	return wrapper.findAll("button").filter((button) => button.text() === text)
}

function headings(wrapper: Wrapper) {
	return wrapper.findAll("h2").map((h) => h.text())
}
