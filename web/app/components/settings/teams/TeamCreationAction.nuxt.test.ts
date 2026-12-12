import type { DOMWrapper } from "@vue/test-utils"
import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
} from "~/composables/api/test-helpers"
import TeamCreationAction from "./TeamCreationAction.vue"
import {
	clearTeleportedOverlays,
	findButtonByText,
	mockAuthOrganization,
	mockResourceManagers,
	mountWithFrozenClock,
	raisedToasts,
	seedAuthSession,
	settleActionSubmit,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const GROUPS_URL = "/api/access-groups"
const CREATED: AccessGroup = {
	id: "team2".padEnd(20, "0"),
	organizationId: "org-1",
	name: "Design",
	image: null,
	userIds: [],
	createdAt: "2026-12-01T00:00:00Z",
	updatedAt: "2026-12-01T00:00:00Z",
}
const EXISTING: AccessGroup = {
	...CREATED,
	id: "team1".padEnd(20, "0"),
	name: "Platform",
}

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares, the picker is teleported into the shared
// <body>, and the submit is driven by the global fake timers
describe("<TeamCreationAction>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		clearTeleportedOverlays()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
		mockAuthOrganization({
			id: "org-1",
			name: "Acme",
			slug: "acme",
			logo: "",
			members: [
				member("u1", "ada", "owner"),
				member("u2", "jonas"),
				member("u3", "lena"),
			],
			invitations: [],
		})
		mockResourceManagers()
		mockEndpoint("GET", GROUPS_URL, () => [EXISTING])
	})

	afterEach(() => {
		vi.useRealTimers()
		disposeMockEndpoints()
	})

	it("refuses an empty name without a request", async ({ expect }) => {
		const creations = mockEndpoint("POST", GROUPS_URL, () => CREATED)
		const wrapper = await mountAction()

		await submit(wrapper)

		expect(creations).toHaveLength(0)
		expect.soft(nameError(wrapper)).not.toBe("")
		expect.soft(wrapper.emitted("close")).toBeUndefined()
	})

	it("lists a picked person and drops them from the picker", async ({
		expect,
	}) => {
		const wrapper = await mountAction()
		await openPicker(wrapper)

		pickerItem("jonas").click()
		await nextTick()

		expect(selectedNames(wrapper)).toEqual(["jonas"])
		expect.soft(pickerNames()).toEqual(["ada", "lena"])
		expect
			.soft(wrapper.text())
			.toContain(t("settings.action-modals.team-creation.people-label"))
	})

	it("takes a person off the list with ×", async ({ expect }) => {
		const wrapper = await mountAction()
		await openPicker(wrapper)
		pickerItem("jonas").click()
		await nextTick()

		await findButtonByText(
			wrapper,
			t(
				"settings.action-modals.team-creation.remove-person-screen-reader-hint",
				{ name: "jonas" },
			),
		).trigger("click")

		expect(selectedNames(wrapper)).toEqual([])
	})

	it("creates a team without people in one request", async ({ expect }) => {
		const creations = mockEndpoint("POST", GROUPS_URL, () => CREATED)
		const memberships = mockEndpoint(
			"PUT",
			`${GROUPS_URL}/${CREATED.id}/members`,
			() => null,
		)
		const wrapper = await mountAction()
		await nameInput(wrapper).setValue("  Design  ")

		await submit(wrapper)

		expect(creations).toHaveLength(1)
		expect.soft(creations[0]?.body).toEqual({ name: "Design" })
		expect.soft(memberships).toHaveLength(0)
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "success",
				title: t("settings.action-modals.team-creation.success-message.title", {
					name: "Design",
				}),
			},
		])
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
	})

	it("adds the picked people to the new team", async ({ expect }) => {
		const creations = mockEndpoint("POST", GROUPS_URL, () => CREATED)
		const memberships = mockEndpoint(
			"PUT",
			`${GROUPS_URL}/${CREATED.id}/members`,
			() => null,
		)
		const wrapper = await mountAction()
		await nameInput(wrapper).setValue("Design")
		await openPicker(wrapper)
		pickerItem("lena").click()
		pickerItem("jonas").click()
		await nextTick()

		await submit(wrapper)

		expect(creations).toHaveLength(1)
		expect.soft(memberships).toHaveLength(1)
		expect.soft(memberships[0]?.body).toEqual({ userIds: ["u3", "u2"] })
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "success",
				title: t("settings.action-modals.team-creation.success-message.title", {
					name: "Design",
				}),
			},
		])
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
	})

	it("says the name is taken when the server refuses it and stays open", async ({
		expect,
	}) => {
		const creations = mockEndpoint("POST", GROUPS_URL, (_call, event) => {
			setResponseStatus(event, 409)

			return { code: "access_group.duplicate_name" }
		})
		const memberships = mockEndpoint(
			"PUT",
			`${GROUPS_URL}/${CREATED.id}/members`,
			() => null,
		)
		const wrapper = await mountAction()
		await nameInput(wrapper).setValue("Design")

		await submit(wrapper)

		expect(creations).toHaveLength(1)
		expect
			.soft(nameError(wrapper))
			.toBe(t("settings.teams.errors.name-taken", { name: "Design" }))
		expect.soft(memberships).toHaveLength(0)
		expect.soft(raisedToasts()).toEqual([])
		expect.soft(wrapper.emitted("close")).toBeUndefined()
	})

	it("warns and stays open when the team cannot be created", async ({
		expect,
	}) => {
		const creations = mockEndpoint("POST", GROUPS_URL, () => {
			throw createError({ status: 500 })
		})
		const memberships = mockEndpoint(
			"PUT",
			`${GROUPS_URL}/${CREATED.id}/members`,
			() => null,
		)
		const wrapper = await mountAction()
		await nameInput(wrapper).setValue("Design")

		await submit(wrapper)

		expect(creations).toHaveLength(1)
		expect.soft(memberships).toHaveLength(0)
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "error",
				title: t("settings.action-modals.team-creation.error-message.title"),
			},
		])
		expect.soft(wrapper.emitted("close")).toBeUndefined()
	})

	it("closes with a warning when the people cannot be added", async ({
		expect,
	}) => {
		const creations = mockEndpoint("POST", GROUPS_URL, () => CREATED)
		const memberships = mockEndpoint(
			"PUT",
			`${GROUPS_URL}/${CREATED.id}/members`,
			() => {
				throw createError({ status: 500 })
			},
		)
		const wrapper = await mountAction()
		await nameInput(wrapper).setValue("Design")
		await openPicker(wrapper)
		pickerItem("jonas").click()
		await nextTick()

		await submit(wrapper)

		expect(creations).toHaveLength(1)
		expect.soft(memberships).toHaveLength(1)
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "success",
				title: t("settings.action-modals.team-creation.success-message.title", {
					name: "Design",
				}),
			},
			{
				type: "error",
				title: t(
					"settings.action-modals.team-creation.people-error-message.title",
				),
				description: t(
					"settings.action-modals.team-creation.people-error-message.description",
					{ name: "Design" },
				),
			},
		])
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
	})

	it("closes without creating anything when cancelled", async ({ expect }) => {
		const creations = mockEndpoint("POST", GROUPS_URL, () => CREATED)
		const wrapper = await mountAction()
		await nameInput(wrapper).setValue("Design")

		await findButtonByText(
			wrapper,
			t("settings.action-modals.team-creation.cancel-button"),
		).trigger("click")

		expect(creations).toHaveLength(0)
		expect.soft(raisedToasts()).toEqual([])
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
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

function mountAction() {
	return mountWithFrozenClock(TeamCreationAction)
}

type Wrapper = Awaited<ReturnType<typeof mountAction>>

function nameInput(wrapper: Wrapper) {
	return wrapper.get<HTMLInputElement>("input[type='text']")
}

// the message is only rendered while the field has an error
function nameError(wrapper: Wrapper) {
	const message = wrapper.find("[data-slot='form-message']")

	return message.exists() ? message.text() : ""
}

function submitButton(wrapper: Wrapper) {
	return findButtonByText(
		wrapper,
		t("settings.action-modals.team-creation.submit-button"),
	)
}

async function openPicker(wrapper: Wrapper) {
	await wrapper.get("[data-slot='combobox-input']").trigger("click")
	await nextTick()
}

// the open picker is teleported into <body>
function pickerNames() {
	return Array.from(
		document.body.querySelectorAll("[data-slot='combobox-item']"),
	).map((el) => el.querySelector(".text-sm")?.textContent.trim())
}

function pickerItem(name: string): HTMLElement {
	const item = Array.from(
		document.body.querySelectorAll<HTMLElement>("[data-slot='combobox-item']"),
	).find((el) => el.querySelector(".text-sm")?.textContent.trim() === name)
	if (!item) {
		throw new Error(`no picker item named ${name}`)
	}

	return item
}

// a picked person's row shows their name above their email
function selectedNames(wrapper: Wrapper) {
	return wrapper
		.findAll(".truncate.text-sm")
		.map((el: DOMWrapper<Element>) => el.text())
}

async function submit(wrapper: Wrapper) {
	await submitButton(wrapper).trigger("submit")
	await settleActionSubmit()
}
