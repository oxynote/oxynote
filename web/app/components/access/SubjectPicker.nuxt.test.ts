import { mountSuspended } from "@nuxt/test-utils/runtime"
import { flushPromises } from "@vue/test-utils"
import { beforeEach, describe, it } from "vitest"
import type { ListedSubject } from "./subject"
import SubjectPicker from "./SubjectPicker.vue"
import { clearTeleportedOverlays, menuItem, t } from "../test-helpers"

const TEAM: ListedSubject = {
	type: "group",
	id: "g1",
	name: "Platform",
	description: "Team, 4 people",
}
const ADA: ListedSubject = {
	type: "user",
	id: "u1",
	name: "ada",
	description: "ada@oxynote.test",
}
const LINUS: ListedSubject = {
	type: "user",
	id: "u2",
	name: "linus",
	description: "kernel@lists.test",
}

// the open list is teleported into the shared <body>
describe("<SubjectPicker>", { concurrent: false }, () => {
	beforeEach(() => {
		clearTeleportedOverlays()
	})

	it("lists teams and people under their group labels", async ({ expect }) => {
		const wrapper = await mountPicker([TEAM, ADA, LINUS])
		await openPicker(wrapper)

		expect(groupLabels()).toEqual([
			t("access.teams-group"),
			t("access.people-group"),
		])
		expect(itemNames()).toEqual(["Platform", "ada", "linus"])
		expect(pickerInput().placeholder).toBe("Search")
	})

	it("leaves out the group labels when only people are offered", async ({
		expect,
	}) => {
		const wrapper = await mountPicker([ADA, LINUS])
		await openPicker(wrapper)

		expect(groupLabels()).toEqual([])
		expect(itemNames()).toEqual(["ada", "linus"])
	})

	it.for([
		{ name: "finds a subject by name", query: "PLAT", expected: ["Platform"] },
		{ name: "finds a person by email", query: "kernel", expected: ["linus"] },
		{
			name: "does not find a team by its description",
			query: "people",
			expected: [],
		},
	])("$name", async ({ query, expected }, { expect }) => {
		const wrapper = await mountPicker([TEAM, ADA, LINUS])
		await openPicker(wrapper)
		await search(query)

		expect(itemNames()).toEqual(expected)
	})

	it("says nothing matches when the search finds nobody", async ({
		expect,
	}) => {
		const wrapper = await mountPicker([TEAM, ADA])
		await openPicker(wrapper)
		await search("zzz")

		expect(itemNames()).toEqual([])
		expect(content()?.textContent).toContain(t("access.no-results"))
	})

	it("says nothing matches when nobody is left to add", async ({ expect }) => {
		const wrapper = await mountPicker([])
		await openPicker(wrapper)

		expect(content()?.textContent).toContain(t("access.no-results"))
	})

	it("asks to add the clicked subject and stays open", async ({ expect }) => {
		const wrapper = await mountPicker([TEAM, ADA])
		await openPicker(wrapper)
		menuItem("ada").click()
		await flushPromises()

		expect(wrapper.emitted("select")).toEqual([[ADA]])
		expect(content()).not.toBeNull()
	})

	it("clears the search when the list closes", async ({ expect }) => {
		const wrapper = await mountPicker([TEAM, ADA])
		await openPicker(wrapper)
		await search("ada")
		pickerInput().dispatchEvent(
			new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
		)
		await flushPromises()
		expect(content()).toBeNull()

		await openPicker(wrapper)

		expect(pickerInput().value).toBe("")
		expect(itemNames()).toEqual(["Platform", "ada"])
	})

	it("aligns the list to the trigger's end", async ({ expect }) => {
		const wrapper = await mountPicker([ADA])
		await openPicker(wrapper)

		expect(content()?.getAttribute("data-align")).toBe("end")
	})

	describe("as a search field", () => {
		it("lists teams and people under their group labels on a click", async ({
			expect,
		}) => {
			const wrapper = await mountField([TEAM, ADA, LINUS])
			await openField(wrapper)

			expect(fieldGroupLabels()).toEqual([
				t("access.teams-group"),
				t("access.people-group"),
			])
			expect(fieldItemNames()).toEqual(["Platform", "ada", "linus"])
			expect(wrapper.get("input").attributes("placeholder")).toBe("Search")
			expect(wrapper.findAll("button")).toHaveLength(0)
		})

		it("finds a person by email as they type", async ({ expect }) => {
			const wrapper = await mountField([TEAM, ADA, LINUS])
			await openField(wrapper)
			await wrapper.get("input").setValue("kernel")
			await flushPromises()

			expect(fieldItemNames()).toEqual(["linus"])
		})

		it("says nothing matches when the search finds nobody", async ({
			expect,
		}) => {
			const wrapper = await mountField([TEAM, ADA])
			await openField(wrapper)
			await wrapper.get("input").setValue("zzz")
			await flushPromises()

			expect(fieldItemNames()).toEqual([])
			expect(fieldList()?.textContent).toContain(t("access.no-results"))
		})

		it("asks to add the clicked subject and stays open", async ({ expect }) => {
			const wrapper = await mountField([TEAM, ADA])
			await openField(wrapper)
			fieldItem("ada").click()
			await flushPromises()

			expect(wrapper.emitted("select")).toEqual([[ADA]])
			expect(fieldList()).not.toBeNull()
		})

		it("names the field by the given label and can be turned off", async ({
			expect,
		}) => {
			const wrapper = await mountField([ADA], {
				disabled: true,
				labelledby: "people-label",
			})
			const input = wrapper.get("input")

			expect(input.attributes("aria-labelledby")).toBe("people-label")
			expect(input.attributes("disabled")).toBeDefined()
		})
	})
})

async function mountPicker(subjects: ListedSubject[]) {
	return await mountSuspended(SubjectPicker, {
		props: { subjects: subjects, placeholder: "Search" },
		slots: { default: () => h("button", { type: "button" }, "Add") },
	})
}

async function mountField(
	subjects: ListedSubject[],
	extra: { disabled?: boolean; labelledby?: string } = {},
) {
	return await mountSuspended(SubjectPicker, {
		props: { subjects: subjects, placeholder: "Search", fill: true, ...extra },
	})
}

async function openField(wrapper: Awaited<ReturnType<typeof mountField>>) {
	await wrapper.get("input").trigger("click")
	await flushPromises()
}

async function openPicker(wrapper: Awaited<ReturnType<typeof mountPicker>>) {
	await wrapper.get("button").trigger("click")
	await flushPromises()
}

function content() {
	return document.body.querySelector("[data-slot='dropdown-menu-content']")
}

function pickerInput(): HTMLInputElement {
	const input = document.body.querySelector<HTMLInputElement>(
		"[data-slot='dropdown-menu-content'] input",
	)
	if (!input) {
		throw new Error("the picker has no search input")
	}

	return input
}

async function search(text: string) {
	const input = pickerInput()
	input.value = text
	input.dispatchEvent(new Event("input", { bubbles: true }))
	await flushPromises()
}

function groupLabels() {
	return Array.from(
		document.body.querySelectorAll(
			"[data-slot='dropdown-menu-content'] [data-slot='dropdown-menu-label']",
		),
	).map((el) => el.textContent.trim())
}

// a row shows the name above the description, so the name is its first line
function itemNames() {
	return Array.from(
		document.body.querySelectorAll(
			"[data-slot='dropdown-menu-content'] [data-slot='dropdown-menu-item'] .text-sm",
		),
	).map((el) => el.textContent.trim())
}

function fieldList() {
	return document.body.querySelector("[data-slot='combobox-list']")
}

function fieldGroupLabels() {
	return Array.from(
		document.body.querySelectorAll("[data-slot='combobox-label']"),
	).map((el) => el.textContent.trim())
}

function fieldItemNames() {
	return Array.from(
		document.body.querySelectorAll("[data-slot='combobox-item'] .text-sm"),
	).map((el) => el.textContent.trim())
}

function fieldItem(name: string): HTMLElement {
	const item = Array.from(
		document.body.querySelectorAll<HTMLElement>("[data-slot='combobox-item']"),
	).find((el) => el.querySelector(".text-sm")?.textContent.trim() === name)
	if (!item) {
		throw new Error(`no item named ${name}`)
	}

	return item
}
