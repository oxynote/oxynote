import { enableAutoUnmount, flushPromises } from "@vue/test-utils"
import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockDeferredEndpoint,
	mockEndpoint,
	type RecordedCall,
} from "~/composables/api/test-helpers"
import DocumentPanel from "./DocumentPanel.vue"
import {
	clearTeleportedOverlays,
	findButtonByText,
	menuItem,
	mountUnderTooltipProvider,
	raisedToasts,
	seedAuthOrganization,
	seedAuthSession,
	settleMutations,
	t,
} from "../test-helpers"

const DOC_ID = "doc".padEnd(20, "0")
const PARENT_ID = "parent".padEnd(20, "0")
const RULES_URL = `/api/documents/${DOC_ID}/access/rules`
const PLATFORM = makeTeam("g1", "Platform", ["u2", "u3"])
const DESIGN = makeTeam("g2", "Design", [])
const UNRULED = (): DocumentAccessRules => ({
	sourceDocumentId: null,
	inherited: false,
	everyone: "hidden",
	grants: [],
	canManage: true,
})

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

enableAutoUnmount(afterEach)

// the query cache, the vue-sonner module mock and the teleported menus are
// app-wide state every mount in the file shares
describe("<DocumentPanel>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		clearTeleportedOverlays()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
		seedWorkspace()
		mockEndpoint("GET", "/api/access-groups", () => [PLATFORM, DESIGN])
		mockEndpoint("GET", "/api/documents/tree", () => [
			{
				id: PARENT_ID,
				documentName: "Handbook",
				icon: "lucide:file",
				protected: false,
				role: "admin",
				children: [
					{
						id: DOC_ID,
						documentName: "Runbook",
						icon: "lucide:file",
						protected: false,
						role: "admin",
					},
				],
			},
		])
	})

	afterEach(disposeMockEndpoints)

	it("lists the grants, then everyone and the workspace owners", async ({
		expect,
	}) => {
		mockRules(
			makeRules([
				grant("group", "g1", "editor", true),
				grant("user", "u2", "admin", true),
			]),
		)
		const wrapper = await mountPanel()

		expect.soft(wrapper.text()).toContain("Platform")
		expect
			.soft(wrapper.text())
			.toContain(t("access.team-description", { count: 2 }, 2))
		expect
			.soft(wrapper.text())
			.toContain(t("access.page.team-maintainers", {}, 2))
		expect.soft(wrapper.text()).toContain("linus@oxynote.test")
		expect.soft(wrapper.text()).toContain(t("access.page.maintainer"))
		expect
			.soft(wrapper.text())
			.toContain(t("access.page.everyone-name", { workspace: "Acme" }))
		expect
			.soft(wrapper.text())
			.toContain(t("access.page.everyone-description", {}, 3))
		expect.soft(wrapper.text()).toContain(t("access.page.owners-name"))
		expect.soft(wrapper.text()).toContain(t("access.page.owners-description"))
		expect.soft(wrapper.text()).toContain(t("access.page.footer"))
		expect
			.soft(searchField(wrapper).attributes("placeholder"))
			.toBe(t("access.page.search-placeholder"))
	})

	it("shows only the field over everyone and the owners without grants", async ({
		expect,
	}) => {
		mockRules(makeRules([]))
		const wrapper = await mountPanel()

		expect.soft(wrapper.findAll("li")).toHaveLength(0)
		expect.soft(wrapper.find(".h-px.bg-border").exists()).toBe(false)
		expect
			.soft(searchField(wrapper).attributes("placeholder"))
			.toBe(t("access.page.search-placeholder"))
	})

	it("offers no changes until the teams have loaded", async ({ expect }) => {
		mockRules(makeRules([grant("group", "g1", "admin", true)]))
		const groups = mockDeferredEndpoint("GET", "/api/access-groups")
		const wrapper = await mountPanel()
		await groups.reached
		expect(searchField(wrapper).exists()).toBe(false)

		groups.resolve([PLATFORM, DESIGN])
		await settleMutations()

		expect(searchField(wrapper).exists()).toBe(true)
	})

	it("adds a person picked in the search as an editor", async ({ expect }) => {
		const api = mockRules(makeRules([grant("user", "u1", "admin", true)]))
		const wrapper = await mountPanel()

		await searchField(wrapper).trigger("click")
		await flushPromises()
		comboboxItem("grace").click()
		await settleMutations()

		expect.soft(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [
						grant("user", "u1", "admin", true),
						grant("user", "u3", "editor", false),
					],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.granted.editor", { name: "grace" }),
			}),
		])
	})

	it.for([
		{
			name: "makes the first subject added to rules without an admin or maintainer both",
			grants: () => [],
			expected: () => grant("user", "u3", "admin", true),
		},
		{
			name: "makes the subject added to rules without an admin an admin",
			grants: () => [grant("user", "u2", "editor", true)],
			expected: () => grant("user", "u3", "admin", false),
		},
		{
			name: "makes the subject added to rules without a maintainer a maintainer",
			grants: () => [grant("user", "u2", "admin", false)],
			expected: () => grant("user", "u3", "editor", true),
		},
	])("$name", async ({ grants, expected }, { expect }) => {
		const api = mockRules(makeRules(grants()))
		const wrapper = await mountPanel()

		await searchField(wrapper).trigger("click")
		await flushPromises()
		comboboxItem("grace").click()
		await settleMutations()

		expect.soft(api.updates).toEqual([
			{
				query: {},
				body: { everyone: "editor", grants: [...grants(), expected()] },
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t(`access.page.toasts.granted.${expected().role}`, {
					name: "grace",
				}),
			}),
		])
	})

	it("drops the maintainer mark of a grant that becomes a viewer", async ({
		expect,
	}) => {
		const api = mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("user", "u2", "editor", true),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "linus")
		menuItem(t("access.page.roles.viewer")).click()
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [
						grant("user", "u1", "admin", true),
						grant("user", "u2", "viewer", false),
					],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.granted.viewer", { name: "linus" }),
			}),
		])
	})

	it("marks a grant as a maintainer with the switch", async ({ expect }) => {
		const api = mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("user", "u2", "editor", false),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "linus")
		maintainerSwitch().click()
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [
						grant("user", "u1", "admin", true),
						grant("user", "u2", "editor", true),
					],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.maintainer-added", { name: "linus" }),
			}),
		])
	})

	it("removes a grant", async ({ expect }) => {
		const api = mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("user", "u2", "editor", false),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "linus")
		menuItem(t("access.page.remove")).click()
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [grant("user", "u1", "admin", true)],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.removed", { name: "linus" }),
			}),
		])
	})

	it.for([
		{
			name: "locks everyone's role on rules without an admin or a maintainer and says why",
			grants: () => [],
			expected: "access.page.missing-roles-footer.both",
		},
		{
			name: "locks everyone's role on rules without an admin and says why",
			grants: () => [grant("user", "u2", "editor", true)],
			expected: "access.page.missing-roles-footer.admin",
		},
		{
			name: "locks everyone's role on rules without a maintainer and says why",
			grants: () => [grant("user", "u2", "admin", false)],
			expected: "access.page.missing-roles-footer.maintainer",
		},
	])("$name", async ({ grants, expected }, { expect }) => {
		mockRules(makeRules(grants()))
		const wrapper = await mountPanel()

		const everyone = wrapper
			.findAll(".h-12")
			.filter((div) =>
				div
					.text()
					.startsWith(t("access.page.everyone-name", { workspace: "Acme" })),
			)
			.at(-1)

		expect.soft(everyone?.text()).toContain(t("access.page.roles.editor"))
		expect.soft(everyone?.find("button").exists()).toBe(false)
		expect
			.soft(everyone?.find(".text-muted-foreground.shrink-0").text())
			.toBe(t("access.page.roles.editor"))
		expect.soft(wrapper.text()).toContain(t(expected))
		expect.soft(wrapper.text()).not.toContain(t("access.page.footer"))
	})

	it.for([
		{
			name: "makes a listed editor admin and maintainer of rules with neither",
			grants: () => [grant("user", "u2", "editor", false)],
			label: "access.page.fill-roles.both",
			expected: () => [grant("user", "u2", "admin", true)],
			toast: "access.page.toasts.admin-and-maintainer",
		},
		{
			name: "makes a listed maintainer admin of rules without one",
			grants: () => [grant("user", "u2", "editor", true)],
			label: "access.page.fill-roles.admin",
			expected: () => [grant("user", "u2", "admin", true)],
			toast: "access.page.toasts.granted.admin",
		},
		{
			name: "makes a listed admin maintainer of rules without one",
			grants: () => [grant("user", "u2", "admin", false)],
			label: "access.page.fill-roles.maintainer",
			expected: () => [grant("user", "u2", "admin", true)],
			toast: "access.page.toasts.maintainer-added",
		},
	])("$name", async ({ grants, label, expected, toast }, { expect }) => {
		const api = mockRules(makeRules(grants()))
		const wrapper = await mountPanel()
		await openRoleMenu(wrapper, "linus")

		menuItem(t(label)).click()
		await settleMutations()

		expect
			.soft(api.updates)
			.toEqual([
				{ query: {}, body: { everyone: "editor", grants: expected() } },
			])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t(toast, { name: "linus" }),
			}),
		])
	})

	it("drops the people a team lists who left when it makes the team maintainer", async ({
		expect,
	}) => {
		const api = mockRules(makeRules([teamGrant("admin", false, ["u9"])]))
		const wrapper = await mountPanel()
		await openRoleMenu(wrapper, "Platform")

		menuItem(t("access.page.fill-roles.maintainer")).click()
		await settleMutations()

		expect.soft(api.updates).toEqual([
			{
				query: {},
				body: { everyone: "editor", grants: [teamGrant("admin", true, [])] },
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.team-maintainer-added", {
					name: "Platform",
				}),
			}),
		])
	})

	it("leaves only the missing roles to change in a grant's menu", async ({
		expect,
	}) => {
		mockRules(makeRules([grant("user", "u2", "editor", false)]))
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "linus")

		for (const role of ["viewer", "editor", "admin"]) {
			expect
				.soft(menuItem(t(`access.page.roles.${role}`)).dataset.disabled)
				.toBe("")
		}

		expect
			.soft(menuItem(t("access.page.fill-roles.both")).dataset.disabled)
			.toBeUndefined()
		expect.soft(menuItem(t("access.page.remove")).dataset.disabled).toBe("")
		expect.soft(maintainerSwitch().disabled).toBe(true)
	})

	it("shows a viewer's role as text when only a maintainer is missing", async ({
		expect,
	}) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", false),
				grant("user", "u2", "viewer", false),
			]),
		)
		const wrapper = await mountPanel()

		const viewer = wrapper
			.findAll("li")
			.find((li) => li.text().startsWith("linus"))

		expect.soft(viewer?.find("button").exists()).toBe(false)
		expect.soft(viewer?.text()).toContain(t("access.page.roles.viewer"))
	})

	it.for([
		{
			name: "says you when you change your own role",
			act: () => {
				menuItem(t("access.page.roles.editor")).click()
			},
			expected: "access.page.toasts.self.granted.editor",
		},
		{
			name: "says you when you stop maintaining",
			act: () => {
				maintainerSwitch().click()
			},
			expected: "access.page.toasts.self.maintainer-removed",
		},
		{
			name: "says you when you remove yourself",
			act: () => {
				menuItem(t("access.page.remove")).click()
			},
			expected: "access.page.toasts.self.removed",
		},
	])("$name", async ({ act, expected }, { expect }) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("user", "u2", "admin", true),
			]),
		)
		const wrapper = await mountPanel()
		await openRoleMenu(wrapper, "ada")

		act()
		await settleMutations()

		expect(raisedToasts()).toEqual([
			expect.objectContaining({ type: "success", title: t(expected) }),
		])
	})

	it("changes what everyone in the workspace may do", async ({ expect }) => {
		const api = mockRules(makeRules([grant("user", "u1", "admin", true)]))
		const wrapper = await mountPanel()

		await findButtonByText(wrapper, t("access.page.roles.editor")).trigger(
			"click",
		)
		menuItem(t("access.page.everyone-role-descriptions.hidden")).click()
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "hidden",
					grants: [grant("user", "u1", "admin", true)],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.everyone.hidden"),
			}),
		])
	})

	it("locks the last admin and maintainer and says why", async ({ expect }) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("user", "u2", "editor", false),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "ada")

		expect
			.soft(menuItem(t("access.page.roles.viewer")).dataset.disabled)
			.toBe("")
		expect
			.soft(menuItem(t("access.page.roles.editor")).dataset.disabled)
			.toBe("")
		expect
			.soft(menuItem(t("access.page.roles.admin")).dataset.disabled)
			.toBe("")
		expect
			.soft(
				menuItem(t("access.page.roles.admin")).querySelector(
					".i-lucide\\:check",
				),
			)
			.not.toBeNull()
		expect.soft(menuItem(t("access.page.remove")).dataset.disabled).toBe("")
		expect.soft(maintainerSwitch().disabled).toBe(true)
		expect
			.soft(document.body.textContent)
			.toContain(t("access.page.keeps-admin-and-maintainer"))
	})

	it("leaves a grant that is not the last admin or maintainer free", async ({
		expect,
	}) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("user", "u2", "admin", true),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "linus")

		expect
			.soft(menuItem(t("access.page.roles.viewer")).dataset.disabled)
			.toBeUndefined()
		expect
			.soft(menuItem(t("access.page.remove")).dataset.disabled)
			.toBeUndefined()
		expect.soft(maintainerSwitch().disabled).toBe(false)
		expect
			.soft(document.body.textContent)
			.not.toContain(t("access.page.keeps-admin-and-maintainer"))
	})

	it("opens a team in place to list its people, marking the team's maintainers", async ({
		expect,
	}) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				teamGrant("editor", false, ["u2"]),
				grant("user", "u3", "editor", true),
			]),
		)
		const wrapper = await mountPanel()

		await openTeam(wrapper)

		const team = wrapper
			.findAll("li")
			.find((li) => li.text().startsWith("Platform"))
		const people = team?.findAll("li") ?? []

		expect
			.soft(people.map((li) => li.text()))
			.toEqual([
				`linus${t("access.page.maintainer")}linus@oxynote.test`,
				"gracegrace@oxynote.test",
			])
	})

	it("offers no way to open a team without people, and marks it", async ({
		expect,
	}) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("group", "g2", "editor", false),
			]),
		)
		const wrapper = await mountPanel()

		const team = wrapper
			.findAll("li")
			.find((li) => li.text().startsWith("Design"))

		expect
			.soft(team?.find("[aria-label]:not([data-slot])").exists())
			.toBe(false)
		expect.soft(team?.find(".i-mingcute\\:right-line").exists()).toBe(false)
		expect.soft(team?.find("[data-slot='collapsible']").exists()).toBe(false)
		expect
			.soft(
				team
					?.findAll("span")
					.find(
						(span) =>
							span.text() === t("access.team-description", { count: 0 }, 0),
					)
					?.classes(),
			)
			.toContain("text-destructive-foreground")
	})

	it("leaves only removal in the menu of a team without people", async ({
		expect,
	}) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("group", "g2", "editor", false),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "Design")

		for (const role of ["viewer", "editor", "admin"]) {
			expect
				.soft(menuItem(t(`access.page.roles.${role}`)).dataset.disabled)
				.toBe("")
		}

		expect.soft(maintainerSwitch().disabled).toBe(true)
		expect
			.soft(menuItem(t("access.page.remove")).dataset.disabled)
			.toBeUndefined()
	})

	it("dims a team without people in the search", async ({ expect }) => {
		mockRules(makeRules([grant("user", "u1", "admin", true)]))
		const wrapper = await mountPanel()

		await searchField(wrapper).trigger("click")
		await flushPromises()

		expect.soft(comboboxItem("Design").dataset.disabled).toBe("")
		expect.soft(comboboxItem("Platform").dataset.disabled).toBeUndefined()
	})

	it("counts no team without people as the admin or maintainer that others need", async ({
		expect,
	}) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				grant("group", "g2", "admin", true),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "ada")

		expect
			.soft(menuItem(t("access.page.roles.editor")).dataset.disabled)
			.toBe("")
		expect.soft(menuItem(t("access.page.remove")).dataset.disabled).toBe("")
		expect.soft(maintainerSwitch().disabled).toBe(true)
		expect
			.soft(document.body.textContent)
			.toContain(t("access.page.keeps-admin-and-maintainer"))
	})

	it.for([
		{
			name: "marks one person in a team as a maintainer with their switch",
			listed: [] as string[],
			person: "linus",
			expected: ["u2"],
			toastKey: "access.page.toasts.maintainer-added",
		},
		{
			name: "unmarks one person in a team with their switch",
			listed: ["u2", "u3"],
			person: "grace",
			expected: ["u2"],
			toastKey: "access.page.toasts.maintainer-removed",
		},
	])("$name", async ({ listed, person, expected, toastKey }, { expect }) => {
		const api = mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				teamGrant("editor", false, listed),
			]),
		)
		const wrapper = await mountPanel()
		await openTeam(wrapper)

		await personSwitch(wrapper, person).trigger("click")
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [
						grant("user", "u1", "admin", true),
						teamGrant("editor", false, expected),
					],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t(toastKey, { name: person }),
			}),
		])
	})

	it.for([
		{
			name: "locks everyone on in a team that maintains the document as a whole",
			team: () => teamGrant("editor", true, []),
			checked: "true",
		},
		{
			name: "locks everyone off in a team of viewers",
			team: () => teamGrant("viewer", false, []),
			checked: "false",
		},
	])("$name", async ({ team, checked }, { expect }) => {
		mockRules(makeRules([grant("user", "u1", "admin", true), team()]))
		const wrapper = await mountPanel()
		await openTeam(wrapper)

		const switches = ["linus", "grace"].map((name) =>
			personSwitch(wrapper, name),
		)

		for (const elem of switches) {
			expect.soft(elem.attributes("aria-checked")).toBe(checked)
			expect.soft(elem.attributes("disabled")).toBeDefined()
		}
	})

	it("keeps the only maintainer a team lists", async ({ expect }) => {
		mockRules(
			makeRules([
				grant("user", "u1", "admin", false),
				teamGrant("editor", false, ["u2"]),
			]),
		)
		const wrapper = await mountPanel()
		await openTeam(wrapper)

		expect
			.soft(personSwitch(wrapper, "linus").attributes("disabled"))
			.toBeDefined()
		expect
			.soft(personSwitch(wrapper, "grace").attributes("disabled"))
			.toBeUndefined()
		expect
			.soft(wrapper.text())
			.toContain(t("access.page.team-maintainers", {}, 1))
	})

	it.for([
		{
			name: "says why the only maintainer a team lists is locked",
			team: () => teamGrant("editor", false, ["u2"]),
			person: "linus",
			expected: "access.page.keeps-admin-and-maintainer",
		},
		{
			name: "offers to remove a maintainer the team lists",
			team: () => teamGrant("editor", false, ["u2", "u3"]),
			person: "linus",
			expected: "access.page.person-maintainer-tooltips.remove",
		},
		{
			name: "offers to make a maintainer of a person the team does not list",
			team: () => teamGrant("editor", false, ["u2"]),
			person: "grace",
			expected: "access.page.person-maintainer-tooltips.add",
		},
		{
			name: "says the whole team maintains the document",
			team: () => teamGrant("editor", true, []),
			person: "linus",
			expected: "access.page.person-maintainer-tooltips.whole-team",
		},
		{
			name: "says a team of viewers cannot maintain the document",
			team: () => teamGrant("viewer", false, []),
			person: "linus",
			expected: "access.page.person-maintainer-tooltips.viewer-team",
		},
		{
			name: "says a document without an admin needs one first",
			team: () => teamGrant("editor", false, ["u2"]),
			person: "grace",
			admin: () => [],
			expected: "access.page.person-maintainer-tooltips.needs-admin",
		},
	])("$name", async ({ team, person, expected, admin }, { expect }) => {
		mockRules(
			makeRules([
				...(admin?.() ?? [grant("user", "u1", "admin", false)]),
				team(),
			]),
		)
		const wrapper = await mountPanel()
		await openTeam(wrapper)
		const trigger = wrapper
			.findAll("[data-slot='tooltip-trigger']")
			.find((elem) =>
				elem
					.find(
						`button[aria-label="${t("access.page.person-maintainer-screen-reader-hint", { name: person })}"]`,
					)
					.exists(),
			)
		expect(trigger).toBeDefined()

		await trigger?.trigger("focus")
		await flushPromises()

		const tooltipId = trigger?.attributes("aria-describedby") ?? ""
		expect
			.soft(document.getElementById(tooltipId)?.textContent)
			.toBe(t(expected))
	})

	it("marks a whole team and forgets the people it listed", async ({
		expect,
	}) => {
		const api = mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				teamGrant("editor", false, ["u2"]),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "Platform")
		maintainerSwitch().click()
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [
						grant("user", "u1", "admin", true),
						teamGrant("editor", true, []),
					],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.team-maintainer-added", {
					name: "Platform",
				}),
			}),
		])
	})

	it("forgets the people a team lists once it becomes a viewer", async ({
		expect,
	}) => {
		const api = mockRules(
			makeRules([
				grant("user", "u1", "admin", true),
				teamGrant("editor", false, ["u2"]),
			]),
		)
		const wrapper = await mountPanel()

		await openRoleMenu(wrapper, "Platform")
		menuItem(t("access.page.roles.viewer")).click()
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [
						grant("user", "u1", "admin", true),
						teamGrant("viewer", false, []),
					],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.granted.viewer", { name: "Platform" }),
			}),
		])
	})

	it("shows a reader who is no admin the people a team lists without switches", async ({
		expect,
	}) => {
		mockRules({
			...makeRules([
				grant("user", "u1", "admin", true),
				teamGrant("editor", false, ["u2"]),
			]),
			canManage: false,
		})
		const wrapper = await mountPanel()
		await openTeam(wrapper)

		const team = wrapper
			.findAll("li")
			.find((li) => li.text().startsWith("Platform"))
		expect(team).toBeDefined()

		expect
			.soft(team?.findAll("li").map((li) => li.text()))
			.toEqual([
				`linus${t("access.page.maintainer")}linus@oxynote.test`,
				"gracegrace@oxynote.test",
			])
		expect.soft(wrapper.find("button[role='switch']").exists()).toBe(false)
	})

	it("shows the rules a document inherits as text, with the way to its own", async ({
		expect,
	}) => {
		const api = mockRules({
			...makeRules([grant("user", "u1", "admin", true)]),
			inherited: true,
			sourceDocumentId: PARENT_ID,
		})
		const wrapper = await mountPanel()

		expect
			.soft(wrapper.text())
			.toContain(t("access.page.inherited", { page: "Handbook" }))
		expect.soft(searchField(wrapper).exists()).toBe(false)
		expect
			.soft(wrapper.find("[data-slot='dropdown-menu-trigger']").exists())
			.toBe(false)

		await findButtonByText(wrapper, t("access.page.customize")).trigger("click")
		await settleMutations()

		expect.soft(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "editor",
					grants: [grant("user", "u1", "admin", true)],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.customized"),
			}),
		])
	})

	it("resets a nested document with its own rules to the inherited ones", async ({
		expect,
	}) => {
		const api = mockRules(makeRules([grant("user", "u1", "admin", true)]))
		const wrapper = await mountPanel()

		expect(wrapper.text()).toContain(t("access.page.own-rules"))

		await findButtonByText(wrapper, t("access.page.reset")).trigger("click")
		await settleMutations()

		expect.soft(api.resets).toHaveLength(1)
		expect.soft(api.updates).toHaveLength(0)
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.reset"),
			}),
		])
	})

	it("shows no rules strip on a top-level document", async ({ expect }) => {
		mockRules(makeRules([grant("user", "u1", "admin", true)]))
		const wrapper = await mountPanel(true)

		expect.soft(wrapper.text()).not.toContain(t("access.page.own-rules"))
		expect.soft(wrapper.text()).not.toContain(t("access.page.reset"))
	})

	it("shows a reader who is no admin the access as text", async ({
		expect,
	}) => {
		mockRules({
			...makeRules([grant("group", "g1", "admin", true)]),
			canManage: false,
		})
		const wrapper = await mountPanel()

		expect.soft(wrapper.text()).toContain(t("access.page.read-only-footer"))
		expect.soft(searchField(wrapper).exists()).toBe(false)
		expect.soft(wrapper.text()).not.toContain(t("access.page.reset"))
		expect
			.soft(wrapper.find("[data-slot='dropdown-menu-trigger']").exists())
			.toBe(false)
		expect
			.soft(
				wrapper
					.find(
						`button[aria-label="${t("access.page.show-team-people", { name: "Platform" })}"]`,
					)
					.exists(),
			)
			.toBe(true)
	})

	it.for([
		{
			code: "document_access.unknown_subject",
			description: "access.page.errors.unknown-subject",
		},
		{
			code: "document_access.unknown_maintainer",
			description: "access.page.errors.unknown-maintainer",
		},
	])(
		"explains a change refused with $code and keeps the old rules",
		async ({ code, description }, { expect }) => {
			const api = mockRules(
				makeRules([
					grant("user", "u1", "admin", true),
					grant("user", "u2", "admin", true),
				]),
				code,
			)
			const wrapper = await mountPanel()

			await openRoleMenu(wrapper, "linus")
			menuItem(t("access.page.remove")).click()
			await settleMutations()

			expect.soft(api.updates).toHaveLength(1)
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "error",
					title: t("access.page.errors.update-failed"),
					description: t(description),
				}),
			])
			expect.soft(wrapper.text()).toContain("linus")
		},
	)

	it("says a document nothing above gives rules has none, with no way back or picker", async ({
		expect,
	}) => {
		mockRules(UNRULED())
		const wrapper = await mountPanel()

		expect.soft(wrapper.text()).toContain(t("access.page.no-rules"))
		expect.soft(wrapper.text()).toContain(t("access.page.customize"))
		expect.soft(wrapper.text()).not.toContain(t("access.page.reset"))
		expect.soft(searchField(wrapper).exists()).toBe(false)
	})

	it("starts the rules of a document nothing above gives rules with the owner as admin and maintainer", async ({
		expect,
	}) => {
		const api = mockRules(UNRULED())
		const wrapper = await mountPanel()

		await findButtonByText(wrapper, t("access.page.customize")).trigger("click")
		await settleMutations()

		expect(api.updates).toEqual([
			{
				query: {},
				body: {
					everyone: "hidden",
					grants: [grant("user", "u1", "admin", true)],
				},
			},
		])
		expect.soft(raisedToasts()).toEqual([
			expect.objectContaining({
				type: "success",
				title: t("access.page.toasts.customized"),
			}),
		])
	})

	it("says so when the rules cannot be read", async ({ expect }) => {
		mockEndpoint("GET", RULES_URL, () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountPanel()

		expect(wrapper.text()).toContain(t("access.page.errors.load-failed"))
	})

	describe("when the document tree changes", { concurrent: false }, () => {
		afterEach(() => {
			useWebSocketStateStore().state = null
		})

		it("reads the rules again", async ({ expect }) => {
			const socket = stubSocket()
			const reads = mockEndpoint("GET", RULES_URL, () =>
				makeRules([grant("user", "u1", "admin", true)]),
			)
			await mountPanel()
			const before = reads.length

			socket.fire(WS_DOCUMENT_TREE_CHANGE_TOPIC)
			await settleMutations()

			expect(reads).toHaveLength(before + 1)
		})

		it("leaves the rules alone while a change is being saved", async ({
			expect,
		}) => {
			const socket = stubSocket()
			const reads = mockEndpoint("GET", RULES_URL, () =>
				makeRules([grant("user", "u1", "admin", true)]),
			)
			const update = mockDeferredEndpoint("PUT", RULES_URL)
			const wrapper = await mountPanel()
			const before = reads.length
			await findButtonByText(wrapper, t("access.page.roles.editor")).trigger(
				"click",
			)
			menuItem(t("access.page.everyone-role-descriptions.hidden")).click()
			await update.reached

			socket.fire(WS_DOCUMENT_TREE_CHANGE_TOPIC)
			await flushPromises()

			expect(reads).toHaveLength(before)
			update.resolve(null)
			await settleMutations()
		})

		it("stops listening once it closes", async ({ expect }) => {
			const socket = stubSocket()
			mockEndpoint("GET", RULES_URL, () => makeRules([]))
			const wrapper = await mountPanel()

			wrapper.unmount()

			expect(socket.unsubscribe).toHaveBeenCalledTimes(1)
		})
	})
})

function seedWorkspace() {
	seedAuthOrganization({
		id: "org-1",
		name: "Acme",
		members: [
			member("u1", "ada", "owner"),
			member("u2", "linus", "member"),
			member("u3", "grace", "member"),
		],
		invitations: [],
	})
}

function member(id: string, name: string, role: Role) {
	return {
		userId: id,
		role: role,
		user: { id: id, name: name, email: `${name}@oxynote.test`, image: null },
	}
}

function makeTeam(id: string, name: string, userIds: string[]): AccessGroup {
	return {
		id: id,
		organizationId: "org-1",
		name: name,
		image: null,
		userIds: userIds,
		createdAt: "2026-01-01T00:00:00Z",
		updatedAt: "2026-01-01T00:00:00Z",
	}
}

function grant(
	type: "user" | "group",
	id: string,
	role: DocumentGrantRole,
	maintainer: boolean,
): DocumentGrant {
	return { subject: { type: type, id: id }, role: role, maintainer: maintainer }
}

function teamGrant(
	role: DocumentGrantRole,
	maintainer: boolean,
	maintainerIds: string[],
): DocumentGrant {
	return {
		...grant("group", "g1", role, maintainer),
		options: { maintainerIds: maintainerIds },
	}
}

function makeRules(grants: DocumentGrant[]): DocumentAccessRules {
	return {
		sourceDocumentId: DOC_ID,
		inherited: false,
		everyone: "editor",
		grants: grants,
		canManage: true,
	}
}

// answers core with rules that a successful change replaces, as the server
// would. A refused change answers with the given code.
function mockRules(rules: DocumentAccessRules, refusal?: string) {
	let saved = rules
	mockEndpoint("GET", RULES_URL, () => saved)
	const updates: RecordedCall[] = mockEndpoint(
		"PUT",
		RULES_URL,
		(call, event) => {
			if (refusal) {
				setResponseStatus(event, 400)

				return { code: refusal }
			}

			saved = { ...saved, ...(call.body as object), inherited: false }

			return null
		},
	)
	const resets = mockEndpoint("DELETE", RULES_URL, () => null)

	return { updates, resets }
}

async function mountPanel(topLevel = false) {
	const wrapper = await mountUnderTooltipProvider(DocumentPanel, {
		props: { documentId: DOC_ID, topLevel: topLevel },
	})
	await settleMutations()

	return wrapper
}

async function openRoleMenu(
	wrapper: Awaited<ReturnType<typeof mountPanel>>,
	name: string,
) {
	await findButtonByText(
		wrapper,
		t("access.page.change-role-screen-reader-hint", { name: name }),
	).trigger("click")
}

async function openTeam(wrapper: Awaited<ReturnType<typeof mountPanel>>) {
	await wrapper
		.get(
			`button[aria-label="${t("access.page.show-team-people", { name: "Platform" })}"]`,
		)
		.trigger("click")
}

function searchField(wrapper: Awaited<ReturnType<typeof mountPanel>>) {
	return wrapper.find("[data-slot='combobox-input']")
}

function comboboxItem(name: string): HTMLElement {
	const item = Array.from(
		document.body.querySelectorAll<HTMLElement>("[data-slot='combobox-item']"),
	).find((el) => el.querySelector(".text-sm")?.textContent.trim() === name)
	if (!item) {
		throw new Error(`no item named ${name}`)
	}

	return item
}

function personSwitch(
	wrapper: Awaited<ReturnType<typeof mountPanel>>,
	name: string,
) {
	return wrapper.get(
		`button[aria-label="${t("access.page.person-maintainer-screen-reader-hint", { name: name })}"]`,
	)
}

function maintainerSwitch() {
	const found = document.body.querySelector<HTMLButtonElement>(
		"[data-slot='dropdown-menu-content'] button[role='switch']",
	)
	if (!found) {
		throw new Error("no maintainer switch")
	}

	return found
}

// stubSocket stands in for the socket. A test fires a topic's message
// itself.
function stubSocket() {
	const handlers = new Map<string, () => void>()
	const unsubscribe = vi.fn()
	useWebSocketStateStore().state = {
		subscribe: (topic: string, handler: () => void) => {
			handlers.set(topic, handler)

			return unsubscribe
		},
	} as never

	return {
		unsubscribe: unsubscribe,
		fire: (topic: string) => {
			handlers.get(topic)?.()
		},
	}
}
