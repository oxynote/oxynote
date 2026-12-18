import { mountSuspended } from "@nuxt/test-utils/runtime"
import type { DOMWrapper } from "@vue/test-utils"
import { createError, setResponseHeader, setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { defineComponent, h } from "vue"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockDeferredEndpoint,
	mockEndpoint,
	runInApp,
} from "~/composables/api/test-helpers"
import TeamPage from "./TeamPage.vue"
import {
	clearTeleportedOverlays,
	findButtonByText,
	menuItem,
	mockAuthOrganization,
	mockResourceManagers,
	raisedToasts,
	seedAuthSession,
	settleMutations,
	stubViewportMatches,
	t,
	WAIT_FOR_OPTIONS,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const TEAM: AccessGroup = {
	id: "team1".padEnd(20, "0"),
	organizationId: "org-1",
	name: "Payments",
	image: null,
	userIds: ["u2", "u3"],
	createdAt: "2026-11-21T00:00:00Z",
	updatedAt: "2026-11-21T00:00:00Z",
}
const OTHER: AccessGroup = {
	...TEAM,
	id: "team2".padEnd(20, "0"),
	name: "Platform",
	userIds: [],
}
const TEAM_URL = `/api/access-groups/${TEAM.id}`
const MEMBERS_URL = `${TEAM_URL}/members`

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares, the viewport is a global stub, and the
// picker is teleported into the shared <body>
describe("<TeamPage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		clearTeleportedOverlays()
		vi.mocked(toast.custom).mockReset()
		stubViewportMatches(true)
		seedWorkspace("owner")
		mockResourceManagers()
		mockEndpoint("GET", "/api/access-groups", () => [TEAM, OTHER])
	})

	afterEach(disposeMockEndpoints)

	it("names the team and shows when it was created under the name", async ({
		expect,
	}) => {
		const wrapper = await mountPage()

		expect(wrapper.get("h2").text()).toBe(TEAM.name)
		expect(wrapper.text()).toContain(
			t("settings.teams.created-on", { date: formatDate(TEAM.createdAt) }),
		)
	})

	it("asks to go back from the link above the title", async ({ expect }) => {
		const wrapper = await mountPage()

		await findButtonByText(wrapper, t("settings.teams.back-button")).trigger(
			"click",
		)

		expect(wrapper.emitted("back")).toHaveLength(1)
		expect.soft(wrapper.emitted("team-deletion")).toBeUndefined()
	})

	describe("name", { concurrent: false }, () => {
		it.for([
			{ name: "saves a new name when the field is left", submit: false },
			{ name: "saves a new name when the form is submitted", submit: true },
		])("$name", async ({ submit }, { expect }) => {
			const calls = mockEndpoint("PUT", TEAM_URL, () => null)
			const wrapper = await mountPage()
			await nameInput(wrapper).setValue("  Billing  ")

			await (submit ? wrapper.get("form") : nameInput(wrapper)).trigger(
				submit ? "submit" : "blur",
			)

			// the save chains vee-validate's validation, the update request and
			// a refetch, none of which the component signals the end of
			await vi.waitFor(() => {
				expect(raisedToasts()).toHaveLength(1)
			}, WAIT_FOR_OPTIONS)
			expect(calls).toHaveLength(1)
			expect.soft(calls[0]?.body).toEqual({ name: "Billing" })
			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.teams.success-messages.name.title"),
				},
			])
		})

		it("shows the new name before the server answers", async ({ expect }) => {
			const put = mockDeferredEndpoint("PUT", TEAM_URL)
			const wrapper = await mountPage()
			await nameInput(wrapper).setValue("Billing")

			await nameInput(wrapper).trigger("blur")
			await put.reached
			await nextTick()

			expect(put.calls).toHaveLength(1)
			expect.soft(wrapper.get("h2").text()).toBe("Billing")
			expect.soft(nameInput(wrapper).element.value).toBe("Billing")

			put.resolve(null)
			await settleMutations()
		})

		it("sends nothing when the name did not change", async ({ expect }) => {
			const calls = mockEndpoint("PUT", TEAM_URL, () => null)
			const wrapper = await mountPage()

			await nameInput(wrapper).trigger("blur")
			await settleMutations()

			expect(calls).toHaveLength(0)
			expect.soft(raisedToasts()).toEqual([])
		})

		it("refuses an empty name without a request", async ({ expect }) => {
			const calls = mockEndpoint("PUT", TEAM_URL, () => null)
			const wrapper = await mountPage()
			await nameInput(wrapper).setValue("   ")

			await nameInput(wrapper).trigger("blur")

			await vi.waitFor(() => {
				expect(nameError(wrapper)).not.toBe("")
			}, WAIT_FOR_OPTIONS)
			expect(calls).toHaveLength(0)
			expect.soft(raisedToasts()).toEqual([])
		})

		it("says the name is taken when the server refuses it", async ({
			expect,
		}) => {
			const calls = mockEndpoint("PUT", TEAM_URL, (_call, event) => {
				setResponseStatus(event, 409)

				return { code: "access_group.duplicate_name" }
			})
			const wrapper = await mountPage()
			await nameInput(wrapper).setValue("Billing")

			await nameInput(wrapper).trigger("blur")

			await vi.waitFor(() => {
				expect(nameError(wrapper)).toBe(
					t("settings.teams.errors.name-taken", { name: "Billing" }),
				)
			}, WAIT_FOR_OPTIONS)
			expect(calls).toHaveLength(1)
			expect.soft(wrapper.get("h2").text()).toBe(TEAM.name)
			expect.soft(nameInput(wrapper).element.value).toBe("Billing")
			expect.soft(raisedToasts()).toEqual([])
		})

		it("warns when the name cannot be saved", async ({ expect }) => {
			const calls = mockEndpoint("PUT", TEAM_URL, () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountPage()
			await nameInput(wrapper).setValue("Billing")

			await nameInput(wrapper).trigger("blur")

			await vi.waitFor(() => {
				expect(raisedToasts()).toHaveLength(1)
			}, WAIT_FOR_OPTIONS)
			expect(calls).toHaveLength(1)
			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "error",
					title: t("settings.teams.errors.toasts.name.title"),
				},
			])
			expect.soft(nameError(wrapper)).toBe("")
			expect.soft(wrapper.get("h2").text()).toBe(TEAM.name)
			expect.soft(nameInput(wrapper).element.value).toBe("Billing")
		})
	})

	describe("people", { concurrent: false }, () => {
		it("lists the team's people and counts them", async ({ expect }) => {
			const wrapper = await mountPage()

			expect(rowNames(wrapper)).toEqual(["jonas", "lena"])
			expect.soft(peopleLabel(wrapper).get("span").text()).toBe("2")
		})

		it("offers only the people not in the team", async ({ expect }) => {
			const wrapper = await mountPage()

			await openPicker(wrapper)

			expect(pickerNames()).toEqual(["ada", "mara"])
		})

		it("adds a picked person before the server answers", async ({ expect }) => {
			const put = mockDeferredEndpoint("PUT", MEMBERS_URL)
			const wrapper = await mountPage()
			await openPicker(wrapper)

			menuItem("mara").click()
			await put.reached
			await nextTick()

			expect(put.calls).toHaveLength(1)
			expect.soft(put.calls[0]?.body).toEqual({ userIds: ["u2", "u3", "u4"] })
			expect.soft(rowNames(wrapper)).toEqual(["jonas", "lena", "mara"])
			expect.soft(peopleLabel(wrapper).get("span").text()).toBe("3")

			put.resolve(null)
			await settleMutations()

			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.teams.success-messages.added.title", {
						name: "mara",
					}),
				},
			])
		})

		it("removes a person with × before the server answers", async ({
			expect,
		}) => {
			const put = mockDeferredEndpoint("PUT", MEMBERS_URL)
			const wrapper = await mountPage()

			await findButtonByText(
				wrapper,
				t("settings.teams.remove-person-screen-reader-hint", {
					name: "jonas",
				}),
			).trigger("click")
			await put.reached
			await nextTick()

			expect(put.calls).toHaveLength(1)
			expect.soft(put.calls[0]?.body).toEqual({ userIds: ["u3"] })
			expect.soft(rowNames(wrapper)).toEqual(["lena"])

			put.resolve(null)
			await settleMutations()

			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.teams.success-messages.removed.title", {
						name: "jonas",
					}),
				},
			])
		})

		it("says you when you add yourself", async ({ expect }) => {
			const groups = mockEndpoint("GET", "/api/access-groups", () => [
				TEAM,
				OTHER,
			])
			const calls = mockEndpoint("PUT", MEMBERS_URL, () => null)
			const wrapper = await mountPage()
			await openPicker(wrapper)

			menuItem("ada").click()
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect.soft(calls[0]?.body).toEqual({ userIds: ["u2", "u3", "u1"] })
			expect.soft(groups).toHaveLength(2)
			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.teams.success-messages.self-added.title"),
				},
			])
		})

		it("says you when you remove yourself", async ({ expect }) => {
			const groups = mockEndpoint("GET", "/api/access-groups", () => [
				{ ...TEAM, userIds: ["u1", "u2"] },
				OTHER,
			])
			const calls = mockEndpoint("PUT", MEMBERS_URL, () => null)
			const wrapper = await mountPage()
			await findButtonByText(
				wrapper,
				t("settings.teams.remove-person-screen-reader-hint", { name: "ada" }),
			).trigger("click")
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect.soft(calls[0]?.body).toEqual({ userIds: ["u2"] })
			expect.soft(groups).toHaveLength(2)
			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.teams.success-messages.self-removed.title"),
				},
			])
		})

		it("warns and shows the saved people when a change fails", async ({
			expect,
		}) => {
			const calls = mockEndpoint("PUT", MEMBERS_URL, () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountPage()

			await findButtonByText(
				wrapper,
				t("settings.teams.remove-person-screen-reader-hint", {
					name: "jonas",
				}),
			).trigger("click")
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect.soft(rowNames(wrapper)).toEqual(["jonas", "lena"])
			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "error",
					title: t("settings.teams.errors.toasts.people.title"),
				},
			])
		})
	})

	it.for([
		{
			code: "access_group.last_admin",
			expected: "settings.teams.errors.toasts.people.last-admin",
		},
		{
			code: "access_group.last_maintainer",
			expected: "settings.teams.errors.toasts.people.last-maintainer",
		},
	])(
		"explains a change to the people refused with $code",
		async ({ code, expected }, { expect }) => {
			mockEndpoint("PUT", MEMBERS_URL, (_call, event) => {
				setResponseStatus(event, 409)

				return { code: code }
			})
			const wrapper = await mountPage()

			await findButtonByText(
				wrapper,
				t("settings.teams.remove-person-screen-reader-hint", { name: "jonas" }),
			).trigger("click")
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{
					type: "error",
					title: t("settings.teams.errors.toasts.people.title"),
					description: t(expected),
				},
			])
		},
	)

	it("asks to delete the team from the danger zone", async ({ expect }) => {
		const wrapper = await mountPage()

		await findButtonByText(
			wrapper,
			t("settings.teams.deletion-button"),
		).trigger("click")

		expect(wrapper.emitted("team-deletion")).toEqual([[TEAM]])
		expect.soft(wrapper.emitted("back")).toBeUndefined()
	})

	describe("picture", { concurrent: false }, () => {
		it("offers to change the picture from a button over it", async ({
			expect,
		}) => {
			const wrapper = await mountPage()

			const button = pictureButton(wrapper)
			expect(button).toBeDefined()
			expect
				.soft(button?.find("[data-slot='avatar']").classes())
				.toContain("rounded-lg")
		})

		it("uploads a picked picture and reads the teams again", async ({
			expect,
		}) => {
			const uploads = mockEndpoint("PUT", `${TEAM_URL}/image`, (_c, event) => {
				setResponseHeader(event, "location", `${TEAM_URL}/image?v=1`)

				return null
			})
			const groups = mockEndpoint("GET", "/api/access-groups", () => [
				{ ...TEAM, image: `${TEAM_URL}/image?v=1` },
				OTHER,
			])
			const wrapper = await mountPage()
			const input = await pickPicture(wrapper)
			await settleMutations()

			expect.soft(uploads).toHaveLength(1)
			expect.soft(groups).toHaveLength(2)
			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "success",
					title: t("settings.teams.success-messages.picture.title"),
				},
			])
			expect.soft(input.element.value).toBe("")
		})

		it("warns when the picture upload fails", async ({ expect }) => {
			mockEndpoint("PUT", `${TEAM_URL}/image`, () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountPage()
			await pickPicture(wrapper)
			await settleMutations()

			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "error",
					title: t("settings.teams.errors.toasts.picture.title"),
				},
			])
		})

		it("says why core refused the picture's file", async ({ expect }) => {
			mockEndpoint("PUT", `${TEAM_URL}/image`, (_c, event) => {
				setResponseStatus(event, 400)

				return { code: "storage.invalid_content_type" }
			})
			const wrapper = await mountPage()
			await pickPicture(wrapper)
			await settleMutations()

			expect.soft(raisedToasts()).toMatchObject([
				{
					type: "error",
					title: t("storage-errors.invalid-content-type.title"),
				},
			])
		})
	})

	describe("for a member who is not an owner", { concurrent: false }, () => {
		beforeEach(() => {
			seedWorkspace("member")
		})

		it("shows the team without the controls that change it", async ({
			expect,
		}) => {
			const wrapper = await mountPage()

			expect(wrapper.find("input[type='text']").exists()).toBe(false)
			expect.soft(pictureButton(wrapper)).toBeUndefined()
			expect.soft(wrapper.text()).toContain(TEAM.name)
			expect.soft(rowNames(wrapper)).toEqual(["jonas", "lena"])
			expect
				.soft(wrapper.text())
				.not.toContain(t("settings.teams.add-people-button"))
			expect.soft(wrapper.text()).not.toContain(
				t("settings.teams.remove-person-screen-reader-hint", {
					name: "jonas",
				}),
			)
			expect
				.soft(wrapper.text())
				.not.toContain(t("settings.teams.danger-zone-title"))
		})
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

// the teams page hands the page its team from the cached list, so the
// host does the same. A change the page makes to the cache then reaches it.
async function mountPage() {
	const host = await mountSuspended(
		defineComponent({
			setup() {
				const { fetchAccessGroups } = useAccessGroupAPI()

				return () =>
					h(TeamPage, {
						team:
							fetchAccessGroups.data.value?.find((g) => g.id === TEAM.id) ??
							TEAM,
					})
			},
		}),
	)
	// the team list loads after the mount
	await settleMutations()

	return host.findComponent(TeamPage)
}

type Wrapper = Awaited<ReturnType<typeof mountPage>>

function formatDate(date: string) {
	return runInApp(() => useNuxtApp().$i18n.d(new Date(date), "short"))
}

function pictureButton(wrapper: Wrapper) {
	return wrapper
		.findAll("button")
		.find((button) =>
			button
				.text()
				.includes(t("settings.teams.picture-change-screen-reader-hint")),
		)
}

function nameInput(wrapper: Wrapper) {
	return wrapper.get<HTMLInputElement>("input[type='text']")
}

// the message is only rendered while the field has an error
function nameError(wrapper: Wrapper) {
	const message = wrapper.find("[data-slot='form-message']")

	return message.exists() ? message.text() : ""
}

function peopleLabel(wrapper: Wrapper) {
	const label = wrapper
		.findAll("h3")
		.find((h) => h.text().startsWith(t("settings.teams.people-label")))
	if (!label) {
		throw new Error("no people label")
	}

	return label
}

// a person's row shows their name above their email
function rowNames(wrapper: Wrapper) {
	return wrapper
		.findAll(".truncate.text-sm")
		.map((el: DOMWrapper<Element>) => el.text())
}

async function openPicker(wrapper: Wrapper) {
	await findButtonByText(
		wrapper,
		t("settings.teams.add-people-button"),
	).trigger("click")
	await nextTick()
}

// the open picker is teleported into <body>
function pickerNames() {
	return Array.from(
		document.body.querySelectorAll("[role='menu'] [role='menuitem']"),
	).map((el) => el.querySelector(".text-sm")?.textContent.trim())
}

async function pickPicture(wrapper: Wrapper) {
	const input = wrapper.get<HTMLInputElement>("input[type='file']")
	Object.defineProperty(input.element, "files", {
		value: [new File(["png"], "team.png", { type: "image/png" })],
	})
	await input.trigger("change")

	return input
}
