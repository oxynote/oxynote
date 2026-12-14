import { flushPromises, type DOMWrapper } from "@vue/test-utils"
import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
} from "~/composables/api/test-helpers"
import MembersPage from "./MembersPage.vue"
import {
	at,
	clearTeleportedOverlays,
	findButtonByText,
	menuItem,
	mockAuthEndpoint,
	mockAuthOrganization,
	mountUnderTooltipProvider,
	openSubMenu,
	raisedToasts,
	seedAuthConfig,
	seedAuthSession,
	settleMutations,
	stubViewportMatches,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares, and the member menus are teleported into
// the shared <body>
describe("<MembersPage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
		// happy-dom reports a wide viewport. The tests run on the narrow
		// layout, and the ones about a wide screen pick it themselves.
		stubViewportMatches(false)
	})

	afterEach(disposeMockEndpoints)

	it("renders the page title and description", async ({ expect }) => {
		seedWorkspace()
		const { wrapper } = await mountPage()

		expect(wrapper.get("h2").text()).toBe(t("settings.workspace.members-title"))
		expect(wrapper.text()).toContain(
			t("settings.workspace.members-description"),
		)
	})

	it("asks to go back when a narrow screen's back button is pressed", async ({
		expect,
	}) => {
		seedWorkspace()
		const { wrapper, page } = await mountPage()
		await findButtonByText(
			wrapper,
			t("settings.back-button-screen-reader-hint"),
		).trigger("click")

		expect(page.emitted("back")).toHaveLength(1)
	})

	it("asks to invite someone from the button beside the members label on a narrow screen", async ({
		expect,
	}) => {
		seedWorkspace()
		const { wrapper, page } = await mountPage()
		const buttons = inviteButtons(wrapper)
		expect(buttons).toHaveLength(1)
		// the members label comes first, and its action shares its parent
		expect(
			wrapper.get("h3").element.parentElement?.contains(at(buttons, 0).element),
		).toBe(true)

		await at(buttons, 0).trigger("click")

		expect(page.emitted("invitation")).toHaveLength(1)
	})

	it("asks to invite someone from the button in the page header on a wide screen", async ({
		expect,
	}) => {
		stubViewportMatches(true)
		seedWorkspace()
		const { wrapper, page } = await mountPage()
		const buttons = inviteButtons(wrapper)
		expect(buttons).toHaveLength(1)
		// the page header stays above the scrolling body
		expect(
			wrapper.get(".overflow-y-auto").element.contains(at(buttons, 0).element),
		).toBe(false)

		await at(buttons, 0).trigger("click")

		expect(page.emitted("invitation")).toHaveLength(1)
	})

	describe("without email", { concurrent: false }, () => {
		beforeEach(() => {
			seedAuthConfig({ emailEnabled: false })
		})

		it("says that invitation links go out by hand", async ({ expect }) => {
			seedWorkspace()
			const { wrapper } = await mountPage()

			expect(wrapper.text()).toContain(
				t("settings.workspace.email-disabled-notice"),
			)
		})

		it("keeps the notice from a member who cannot invite", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada"), member("u2", "linus", "owner")],
			})
			const { wrapper } = await mountPage()

			expect(wrapper.text()).not.toContain(
				t("settings.workspace.email-disabled-notice"),
			)
		})
	})

	// settings can be opened without the login page having filled the auth
	// config cache first, so the page has to fetch it itself
	it("shows the notice once the server's config arrives", async ({
		expect,
	}) => {
		mockEndpoint(
			"GET",
			"http://test.local/auth-realtime/api/auth-config",
			() => ({ methods: ["email-password"], emailEnabled: false }),
		)
		seedWorkspace()

		const { wrapper } = await mountPage()
		await settleMutations()

		expect(wrapper.text()).toContain(
			t("settings.workspace.email-disabled-notice"),
		)
	})

	it("shows no email notice where email is delivered", async ({ expect }) => {
		seedAuthConfig()
		seedWorkspace()
		const { wrapper } = await mountPage()

		expect(wrapper.text()).not.toContain(
			t("settings.workspace.email-disabled-notice"),
		)
	})

	describe("member list", { concurrent: false }, () => {
		beforeEach(() => {
			clearTeleportedOverlays()
			seedAuthConfig()
		})

		it("lists the joined members under a label with their count", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()

			expect(wrapper.text()).toContain("ada")
			expect(wrapper.text()).toContain("linus@oxynote.test")
			expect(listLabels(wrapper)).toEqual([
				{ title: t("settings.workspace.members-label"), count: "2" },
			])
		})

		it("lists a pending invitation by its email under a label of its own", async ({
			expect,
		}) => {
			seedWorkspace({
				invitations: [
					{
						id: "inv-1",
						organizationId: "org-1",
						status: "pending",
						email: "grace@oxynote.test",
						role: "member",
					},
				],
			})
			const { wrapper } = await mountPage()

			expect(wrapper.text()).toContain("grace@oxynote.test")
			expect(listLabels(wrapper)).toEqual([
				{ title: t("settings.workspace.members-label"), count: "1" },
				{ title: t("settings.workspace.pending-label"), count: "1" },
			])
		})

		it("leaves an accepted invitation out of the list", async ({ expect }) => {
			seedWorkspace({
				invitations: [
					{
						id: "inv-1",
						organizationId: "org-1",
						status: "accepted",
						email: "grace@oxynote.test",
						role: "member",
					},
				],
			})
			const { wrapper } = await mountPage()

			expect(wrapper.text()).not.toContain("grace@oxynote.test")
		})

		it("counts members and pending invitations against the member limit", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
				invitations: [invitation("u2")],
			})
			const { wrapper } = await mountPage()

			expect(wrapper.text()).toContain(
				t("settings.workspace.members-limit", { current: 3, max: 5 }),
			)
		})

		it("shows no member limit when there is none", async ({ expect }) => {
			seedAuthConfig({ maxOrganizationMembers: null })
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()

			// the limit would be the only paragraph after the description
			expect(wrapper.findAll("p").map((p) => p.text())).toEqual([
				t("settings.workspace.members-description"),
			])
		})

		it("shows when a member joined on a wide screen", async ({ expect }) => {
			stubViewportMatches(true)
			seedWorkspace()
			const { wrapper } = await mountPage()

			expect(wrapper.text()).toContain(t("settings.workspace.joined-label"))
			expect(wrapper.text()).toContain("Jan 1, 2026")
		})

		it("leaves the date column out on a narrow screen", async ({ expect }) => {
			seedWorkspace()
			const { wrapper } = await mountPage()

			expect(wrapper.text()).not.toContain(t("settings.workspace.joined-label"))
			expect(wrapper.text()).not.toContain("Jan 1, 2026")
		})

		it("shows a pending invitation as not accepted yet beside its invited date on a wide screen", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({ invitations: [invitation("u1", "2026-02-03T12:00:00Z")] })
			const { wrapper } = await mountPage()

			const row = memberRow(wrapper, "grace@oxynote.test").text()
			expect(row).toContain(
				t("settings.workspace.invitation-pending-description"),
			)
			expect(row).toContain(t("settings.workspace.invited-label"))
			expect(row).toContain("Feb 3, 2026")
		})

		it("shows a pending invitation as not accepted yet without a date on a narrow screen", async ({
			expect,
		}) => {
			seedWorkspace({ invitations: [invitation("u1", "2026-02-03T12:00:00Z")] })
			const { wrapper } = await mountPage()

			const row = memberRow(wrapper, "grace@oxynote.test").text()
			expect(row).toContain(
				t("settings.workspace.invitation-pending-description"),
			)
			expect(row).not.toContain(t("settings.workspace.invited-label"))
			expect(row).not.toContain("Feb 3, 2026")
		})

		it("gives a joined member their default avatar", async ({ expect }) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})

			const { wrapper } = await mountPage()
			await flushPromises()

			const row = memberRow(wrapper, "linus@oxynote.test")
			expect(
				row.get("[data-slot='avatar-fallback'] img").attributes("src"),
			).toBe(defaultAvatar("user", "u2"))
			expect(row.find(".border-dashed").exists()).toBe(false)
		})

		it("gives a pending invitation a dashed placeholder instead of an avatar", async ({
			expect,
		}) => {
			seedWorkspace({ invitations: [invitation("u1")] })

			const { wrapper } = await mountPage()
			await flushPromises()

			const row = memberRow(wrapper, "grace@oxynote.test")
			expect(row.get(".border-dashed .iconify").classes()).toContain(
				"i-mingcute:user-1-line",
			)
			expect(row.find("[data-slot='avatar']").exists()).toBe(false)
		})

		it("offers the signed-in user only an email copy on their own row", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace()
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "ada@oxynote.test")

			expect(openMenuItems()).toEqual([
				t("settings.workspace.member-options.copy-email.title"),
			])
		})

		it("offers an email copy and a destructive removal on another joined member's row", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "linus@oxynote.test")

			expect(openMenuItems()).toEqual([
				t("settings.workspace.member-options.copy-email.title"),
				t("settings.workspace.member-options.delete.title"),
			])
			expect(
				menuItem(
					t("settings.workspace.member-options.delete.title"),
				).getAttribute("data-variant"),
			).toBe("destructive")
		})

		it("offers an email copy, a link copy and a destructive revoke on a pending row", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({ invitations: [invitation("u1")] })
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "grace@oxynote.test")

			expect(openMenuItems()).toEqual([
				t("settings.workspace.member-options.copy-email.title"),
				t("settings.workspace.member-options.copy-link.title"),
				t("settings.workspace.member-options.revoke.title"),
			])
			expect(
				menuItem(
					t("settings.workspace.member-options.revoke.title"),
				).getAttribute("data-variant"),
			).toBe("destructive")
		})

		it("copies a member's email from their options menu", async ({
			expect,
		}) => {
			const writeText = vi
				.spyOn(navigator.clipboard, "writeText")
				.mockResolvedValue(undefined)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "linus@oxynote.test")

			menuItem(t("settings.workspace.member-options.copy-email.title")).click()
			await settleMutations()

			expect(writeText).toHaveBeenCalledExactlyOnceWith("linus@oxynote.test")
			expect(raisedToasts()).toMatchObject([
				{ type: "success", title: t("settings.workspace.email-copied") },
			])
		})

		it("labels each member and pending invitation with their role", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
				invitations: [invitation("u2")],
			})
			const { wrapper } = await mountPage()

			const rows = memberRows(wrapper).map((row) => row.text())
			expect(rows).toHaveLength(3)
			expect(rows[0]).toContain(t("general.member-roles.owner"))
			expect(rows[1]).toContain(t("general.member-roles.member"))
			expect(rows[2]).toContain(t("general.member-roles.owner"))
		})

		it("offers a role picker only on the other joined members' rows", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
				invitations: [invitation("u2")],
			})
			const { wrapper } = await mountPage()

			expect(
				memberRows(wrapper).map((row) =>
					row.find("[role='combobox']").exists(),
				),
			).toEqual([false, true, false])
		})

		it("leaves the role out of the row on a narrow screen", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()

			const rows = memberRows(wrapper)
			expect
				.soft(rows.map((row) => row.find("[role='combobox']").exists()))
				.toEqual([false, false])
			expect
				.soft(at(rows, 0).text())
				.not.toContain(t("general.member-roles.owner"))
		})

		it("changes a role from the options menu on a narrow screen", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const calls = mockAuthEndpoint("organization/update-member-role", () => ({
				id: "member-u2",
			}))
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "linus@oxynote.test")
			await openSubMenu(t("settings.workspace.member-options.role.title"))

			menuItem(t("general.member-role-descriptions.owner")).click()
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ memberId: "member-u2", role: "owner" })
		})

		it("marks the member's role in the options menu on a narrow screen", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "linus@oxynote.test")
			await openSubMenu(t("settings.workspace.member-options.role.title"))

			expect(
				(["owner", "member"] as const).map(
					(role) =>
						menuItem(
							t(`general.member-role-descriptions.${role}`),
						).querySelector("[class*='i-lucide:check']") !== null,
				),
			).toEqual([false, true])
		})

		it("disables the role list in the options menu on the user's own row", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "ada@oxynote.test")
			await openSubMenu(t("settings.workspace.member-options.role.title"))

			expect(
				(["owner", "member"] as const).map((role) =>
					menuItem(t(`general.member-role-descriptions.${role}`)).hasAttribute(
						"data-disabled",
					),
				),
			).toEqual([true, true])
		})

		it("keeps the role out of the options menu on a wide screen", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "linus@oxynote.test")

			expect(openMenuItems()).not.toContain(
				t("settings.workspace.member-options.role.title"),
			)
		})

		it("explains each role in the role picker", async ({ expect }) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper } = await mountPage()
			await openRolePicker(wrapper)

			expect(
				Array.from(document.body.querySelectorAll("[role='option']")).map((o) =>
					o.textContent.replace(/\s+/g, " ").trim(),
				),
			).toEqual(
				(["owner", "member"] as const).map(
					(role) =>
						`${t(`general.member-roles.${role}`)}${t(`general.member-role-descriptions.${role}`)}`,
				),
			)
		})

		it("changes the role picked from a member's role picker", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const calls = mockAuthEndpoint("organization/update-member-role", () => ({
				id: "member-u2",
			}))
			// the cache keeps the member, so only a refetch shows the owner.
			mockAuthEndpoint(
				"organization/get-full-organization",
				() => ({
					id: "org-1",
					name: "Acme",
					slug: "acme-corp",
					logo: "",
					members: [
						member("u1", "ada", "owner"),
						member("u2", "linus", "owner"),
					],
					invitations: [],
				}),
				"GET",
			)
			const { wrapper } = await mountPage()
			await openRolePicker(wrapper)

			pickRole(t("general.member-roles.owner"))
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ memberId: "member-u2", role: "owner" })
			expect(at(memberRows(wrapper), 1).text()).toContain(
				t("general.member-roles.owner"),
			)
			expect(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.workspace.success-messages.role.title"),
					description: {
						keypath:
							"settings.workspace.success-messages.role.description.owner",
						params: { name: "linus", role: t("general.member-roles.owner") },
					},
				},
			])
		})

		it("leaves the role alone when the member's own role is picked", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const calls = mockAuthEndpoint("organization/update-member-role", () => ({
				id: "member-u2",
			}))
			const { wrapper } = await mountPage()
			await openRolePicker(wrapper)

			pickRole(t("general.member-roles.member"))
			await settleMutations()

			expect(calls).toHaveLength(0)
		})

		it("tells the owner why a role change failed", async ({ expect }) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			mockAuthEndpoint("organization/update-member-role", (_, event) => {
				setResponseStatus(event, 400)

				return {
					code: "ROLE_NOT_FOUND",
					message: "ROLE_NOT_FOUND: owner",
				}
			})
			const { wrapper } = await mountPage()
			await openRolePicker(wrapper)

			pickRole(t("general.member-roles.owner"))
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{
					type: "error",
					title: t("settings.workspace.errors.toasts.role.title"),
					description: t("settings.workspace.errors.toasts.role.description"),
				},
			])
		})

		it("asks to remove the member picked from their options menu", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
			})
			const { wrapper, page } = await mountPage()
			await openMemberOptions(wrapper, "linus@oxynote.test")

			menuItem(t("settings.workspace.member-options.delete.title")).click()
			await nextTick()

			expect(page.emitted("member-removal")).toHaveLength(1)
			expect(page.emitted("member-removal")?.[0]?.[0]).toMatchObject({
				id: "member-u2",
			})
		})

		it("asks to revoke the invitation picked from its options menu", async ({
			expect,
		}) => {
			seedWorkspace({ invitations: [invitation("u1")] })
			const { wrapper, page } = await mountPage()
			await openMemberOptions(wrapper, "grace@oxynote.test")

			menuItem(t("settings.workspace.member-options.revoke.title")).click()
			await nextTick()

			expect(page.emitted("member-removal")).toHaveLength(1)
			expect(page.emitted("member-removal")?.[0]?.[0]).toMatchObject({
				id: "inv-1",
				invitationPending: true,
			})
		})

		it("copies a pending invitation's link to hand over", async ({
			expect,
		}) => {
			const writeText = vi
				.spyOn(navigator.clipboard, "writeText")
				.mockResolvedValue(undefined)
			seedWorkspace({
				members: [member("u1", "ada", "owner"), member("u2", "linus")],
				invitations: [invitation("u2")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "grace@oxynote.test")

			menuItem(t("settings.workspace.member-options.copy-link.title")).click()
			await settleMutations()

			expect(writeText).toHaveBeenCalledTimes(1)
			expect(writeText).toHaveBeenCalledWith(
				"http://test.local/accept-invite?id=inv-1&email=grace%40oxynote.test&inviter=linus&orgName=Acme&orgId=org-1",
			)
			expect(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.workspace.invitation-link-copied"),
				},
			])
		})

		it("names the signed-in user as inviter once the inviter has left", async ({
			expect,
		}) => {
			const writeText = vi
				.spyOn(navigator.clipboard, "writeText")
				.mockResolvedValue(undefined)
			seedWorkspace({ invitations: [invitation("u9")] })
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "grace@oxynote.test")

			menuItem(t("settings.workspace.member-options.copy-link.title")).click()
			await settleMutations()

			expect(writeText).toHaveBeenCalledWith(
				expect.stringContaining("&inviter=ada&"),
			)
		})
	})

	describe("for a member who is not an owner", { concurrent: false }, () => {
		beforeEach(() => {
			clearTeleportedOverlays()
			seedAuthConfig()
		})

		it("shows the members without the controls that change them", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada"), member("u2", "linus", "owner")],
				invitations: [invitation("u2")],
			})
			const { wrapper } = await mountPage()

			expect.soft(memberRows(wrapper)).toHaveLength(3)
			expect.soft(inviteButtons(wrapper)).toHaveLength(0)
			expect.soft(wrapper.find("[role='combobox']").exists()).toBe(false)
		})

		it("shows no invite button in the page header on a wide screen", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada"), member("u2", "linus", "owner")],
			})
			const { wrapper } = await mountPage()

			expect(wrapper.text()).toContain(t("settings.workspace.joined-label"))
			expect(inviteButtons(wrapper)).toHaveLength(0)
		})

		it("offers only an email copy in a member's options menu", async ({
			expect,
		}) => {
			stubViewportMatches(true)
			seedWorkspace({
				members: [member("u1", "ada"), member("u2", "linus", "owner")],
				invitations: [invitation("u2")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "grace@oxynote.test")

			expect(openMenuItems()).toEqual([
				t("settings.workspace.member-options.copy-email.title"),
			])
		})

		it("offers only the role list and an email copy on a narrow screen", async ({
			expect,
		}) => {
			seedWorkspace({
				members: [member("u1", "ada"), member("u2", "linus", "owner")],
				invitations: [invitation("u2")],
			})
			const { wrapper } = await mountPage()
			await openMemberOptions(wrapper, "grace@oxynote.test")

			expect(openMenuItems()).toEqual([
				t("settings.workspace.member-options.role.title"),
				t("settings.workspace.member-options.copy-email.title"),
			])
		})
	})
})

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

function invitation(inviterId: string, createdAt?: string) {
	return {
		id: "inv-1",
		organizationId: "org-1",
		status: "pending",
		email: "grace@oxynote.test",
		role: "owner",
		inviterId: inviterId,
		createdAt: createdAt,
	}
}

function seedWorkspace(
	overrides: { members?: unknown[]; invitations?: unknown[] } = {},
) {
	mockAuthOrganization({
		id: "org-1",
		name: "Acme",
		slug: "acme-corp",
		logo: "",
		members: overrides.members ?? [member("u1", "ada", "owner")],
		invitations: overrides.invitations ?? [],
	})
}

async function mountPage() {
	const wrapper = await mountUnderTooltipProvider(MembersPage, {})

	return { wrapper, page: wrapper.findComponent(MembersPage) }
}

function inviteButtons(
	wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"],
) {
	const text = t("settings.workspace.invitation-button")

	return wrapper.findAll("button").filter((button) => button.text() === text)
}

// a row spreads a member and their controls apart, and a list label does
// the same with its action. Only a row holds an options button.
function memberRows(wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"]) {
	return wrapper
		.findAll(".justify-between")
		.filter((el) => optionsButton(el) !== undefined)
}

// each list's label, and the count in the pill beside it
function listLabels(wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"]) {
	return wrapper.findAll("h3").map((label) => ({
		// the title is the label's own text, outside the pill
		title: Array.from(label.element.childNodes)
			.filter((node) => node.nodeType === Node.TEXT_NODE)
			.map((node) => node.textContent)
			.join("")
			.trim(),
		count: label.find("span").text(),
	}))
}

// the row is found by the email it shows
function memberRow(
	wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"],
	email: string,
) {
	const row = memberRows(wrapper).find((r) => r.text().includes(email))
	if (!row) {
		throw new Error(`no member row for "${email}"`)
	}

	return row
}

function optionsButton(row: DOMWrapper<Element>) {
	const hint = t("settings.workspace.members-option-button-screen-reader-hint")

	return row.findAll("button").find((button) => button.text() === hint)
}

async function openMemberOptions(
	wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"],
	email: string,
) {
	await optionsButton(memberRow(wrapper, email))?.trigger("click")
}

// the open menu is teleported into <body>
function openMenuItems() {
	return Array.from(
		document.body.querySelectorAll("[role='menu'] [role^='menuitem']"),
	).map((el) => el.textContent.trim())
}

// the tests that pick a role render one picker, on the other member's row
async function openRolePicker(
	wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"],
) {
	await wrapper.get("[role='combobox']").trigger("keydown", { key: "Enter" })
	await nextTick()
}

// the open list is teleported into <body>. An option shows the role's name
// above its description, so it is found by the name's line.
function pickRole(label: string) {
	const option = Array.from(
		document.body.querySelectorAll("[role='option']"),
	).find(
		(o) =>
			o.querySelector(".text-popover-foreground")?.textContent.trim() === label,
	)
	if (!option) {
		throw new Error(`no role option "${label}"`)
	}

	option.dispatchEvent(
		new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
	)
}
