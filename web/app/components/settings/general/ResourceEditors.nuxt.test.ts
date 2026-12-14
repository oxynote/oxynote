import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	type RecordedCall,
} from "~/composables/api/test-helpers"
import ResourceEditors from "./ResourceEditors.vue"
import {
	clearTeleportedOverlays,
	findButtonByText,
	menuItem,
	mountUnderTooltipProvider,
	raisedToasts,
	seedAuthOrganization,
	seedAuthSession,
	settleMutations,
	stubViewportMatches,
	t,
} from "../../test-helpers"

const PLATFORM = makeTeam("g1", "Platform", ["u2", "u3"])
const PAYMENTS = makeTeam("g2", "Payments", [])

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// the query cache, the vue-sonner module mock and the teleported picker
// are app-wide state every mount in the file shares
describe("<ResourceEditors>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		clearTeleportedOverlays()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
		stubViewportMatches(true)
	})

	afterEach(disposeMockEndpoints)

	it("lists the editors under the resource's label with their count", async ({
		expect,
	}) => {
		seedWorkspace("owner")
		const api = mockAccess([
			{ type: "group", id: "g1" },
			{ type: "user", id: "u2" },
		])
		const wrapper = await mountEditors("variables")

		expect(wrapper.get("h3").text()).toBe(
			`${t("settings.workspace.editors.variables.title")} 2`,
		)
		expect(rowNames(wrapper)).toEqual(["Platform", "linus"])
		expect(wrapper.text()).toContain(
			t("access.team-description", { count: 2 }, 2),
		)
		expect(wrapper.text()).toContain("linus@oxynote.test")
		expect.soft(api.resourceReads).toHaveLength(1)
		expect.soft(api.groupReads).toHaveLength(1)
		expect.soft(api.updates).toHaveLength(0)
	})

	it("skips an editor who has left the workspace", async ({ expect }) => {
		seedWorkspace("owner")
		mockAccess([
			{ type: "user", id: "gone" },
			{ type: "user", id: "u2" },
		])
		const wrapper = await mountEditors("variables")

		expect(rowNames(wrapper)).toEqual(["linus"])
	})

	it.for(["variables", "data-sources", "tags"] as const)(
		"says only owners edit %s while nobody else is listed",
		async (resource, { expect }) => {
			seedWorkspace("owner")
			mockAccess([], resource)
			const wrapper = await mountEditors(resource)

			expect(wrapper.get("h3").text()).toBe(
				`${t(`settings.workspace.editors.${resource}.title`)} 0`,
			)
			expect(wrapper.text()).toContain(
				t(`settings.workspace.editors.${resource}.empty`),
			)
			expect(rowNames(wrapper)).toEqual([])
		},
	)

	describe("for an owner", { concurrent: false }, () => {
		beforeEach(() => {
			seedWorkspace("owner")
		})

		it("offers the add button", async ({ expect }) => {
			mockAccess([])
			const wrapper = await mountEditors("variables")

			expect(addButton(wrapper).text()).toBe(
				t("settings.workspace.editors.add-button"),
			)
		})

		it("offers the teams and people who are neither editors nor owners", async ({
			expect,
		}) => {
			mockAccess([
				{ type: "group", id: "g1" },
				{ type: "user", id: "u2" },
			])
			const wrapper = await mountEditors("variables")
			await addButton(wrapper).trigger("click")
			await settleMutations()

			expect(offeredNames()).toEqual(["Payments", "grace"])
		})

		it("adds the picked subject to the saved list and says so", async ({
			expect,
		}) => {
			const api = mockAccess([{ type: "group", id: "g1" }])
			const wrapper = await mountEditors("variables")
			await addButton(wrapper).trigger("click")
			await settleMutations()

			menuItem("grace").click()
			await settleMutations()

			expect(api.updates).toHaveLength(1)
			expect.soft(api.updates[0]?.body).toEqual({
				managers: [
					{ type: "group", id: "g1" },
					{ type: "user", id: "u3" },
				],
			})
			expect.soft(rowNames(wrapper)).toEqual(["Platform", "grace"])
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("settings.workspace.editors.variables.added", {
						name: "grace",
					}),
				}),
			])
			// the saved list is read again after the change
			expect.soft(api.resourceReads).toHaveLength(2)
		})

		it("removes the subject from the saved list and says so", async ({
			expect,
		}) => {
			const api = mockAccess(
				[
					{ type: "group", id: "g1" },
					{ type: "user", id: "u2" },
				],
				"tags",
			)
			const wrapper = await mountEditors("tags")
			await findButtonByText(
				wrapper,
				t("settings.workspace.editors.remove-screen-reader-hint", {
					name: "Platform",
				}),
			).trigger("click")
			await settleMutations()

			expect(api.updates).toHaveLength(1)
			expect.soft(api.updates[0]?.body).toEqual({
				managers: [{ type: "user", id: "u2" }],
			})
			expect.soft(rowNames(wrapper)).toEqual(["linus"])
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("settings.workspace.editors.tags.removed", {
						name: "Platform",
					}),
				}),
			])
		})

		it("says you when you remove yourself", async ({ expect }) => {
			const api = mockAccess(
				[
					{ type: "user", id: "u1" },
					{ type: "user", id: "u2" },
				],
				"tags",
			)
			const wrapper = await mountEditors("tags")
			await findButtonByText(
				wrapper,
				t("settings.workspace.editors.remove-screen-reader-hint", {
					name: "ada",
				}),
			).trigger("click")
			await settleMutations()

			expect(api.updates).toHaveLength(1)
			expect.soft(api.updates[0]?.body).toEqual({
				managers: [{ type: "user", id: "u2" }],
			})
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "success",
					title: t("settings.workspace.editors.tags.self-removed"),
				}),
			])
			expect.soft(api.resourceReads).toHaveLength(2)
			expect.soft(api.groupReads).toHaveLength(1)
		})

		it("shows the saved list again and says so when the change fails", async ({
			expect,
		}) => {
			const api = mockAccess([{ type: "user", id: "u2" }], "variables", true)
			const wrapper = await mountEditors("variables")
			await findButtonByText(
				wrapper,
				t("settings.workspace.editors.remove-screen-reader-hint", {
					name: "linus",
				}),
			).trigger("click")
			await settleMutations()

			expect(api.updates).toHaveLength(1)
			expect.soft(rowNames(wrapper)).toEqual(["linus"])
			expect.soft(raisedToasts()).toEqual([
				expect.objectContaining({
					type: "error",
					title: t("settings.workspace.editors.errors.toasts.update.title"),
				}),
			])
		})
	})

	describe("for a member", { concurrent: false }, () => {
		beforeEach(() => {
			seedWorkspace("member")
		})

		it("lists the editors without the controls that change them", async ({
			expect,
		}) => {
			const api = mockAccess([
				{ type: "group", id: "g1" },
				{ type: "user", id: "u2" },
			])
			const wrapper = await mountEditors("variables")

			expect(rowNames(wrapper)).toEqual(["Platform", "linus"])
			expect.soft(wrapper.findAll("button")).toHaveLength(0)
			expect.soft(api.updates).toHaveLength(0)
		})
	})
})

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

function member(id: string, name: string, role: string) {
	return {
		id: `member-${id}`,
		organizationId: "org-1",
		userId: id,
		role: role,
		createdAt: "2026-01-01T00:00:00Z",
		user: { name: name, email: `${name}@oxynote.test`, image: "" },
	}
}

// the signed-in user is ada, with the given role. mara is another owner.
function seedWorkspace(role: Role) {
	seedAuthOrganization({
		id: "org-1",
		name: "Acme",
		members: [
			member("u1", "ada", role),
			member("u2", "linus", "member"),
			member("u3", "grace", "member"),
			member("u4", "mara", "owner"),
		],
		invitations: [],
	})
}

// answers core with a list of managers that a successful change replaces,
// as the server would
function mockAccess(
	managers: AccessSubject[],
	resource: AccessResource = "variables",
	failUpdate = false,
) {
	let saved = managers
	const resourceReads = mockEndpoint("GET", "/api/access/resources", () =>
		(["tags", "variables", "data-sources"] as const).map((r) => ({
			resource: r,
			managers: r === resource ? saved : [],
			canEdit: true,
		})),
	)
	const groupReads = mockEndpoint("GET", "/api/access-groups", () => [
		PLATFORM,
		PAYMENTS,
	])
	const updates: RecordedCall[] = mockEndpoint(
		"PUT",
		`/api/access/resources/${resource}`,
		(call) => {
			if (failUpdate) {
				throw createError({ status: 500 })
			}

			saved = (call.body as { managers: AccessSubject[] }).managers

			return null
		},
	)

	return { resourceReads, groupReads, updates }
}

async function mountEditors(resource: AccessResource) {
	const wrapper = await mountUnderTooltipProvider(ResourceEditors, {
		props: { resource: resource },
	})
	await settleMutations()

	return wrapper
}

function addButton(wrapper: Awaited<ReturnType<typeof mountEditors>>) {
	return wrapper.get("[data-slot='dropdown-menu-trigger']")
}

// a row shows the name above the description, so the name is its first line
function rowNames(wrapper: Awaited<ReturnType<typeof mountEditors>>) {
	return wrapper.findAll(".truncate.text-sm").map((el) => el.text())
}

function offeredNames() {
	return Array.from(
		document.body.querySelectorAll(
			"[data-slot='dropdown-menu-content'] [data-slot='dropdown-menu-item'] .text-sm",
		),
	).map((el) => el.textContent.trim())
}
