import { mountSuspended } from "@nuxt/test-utils/runtime"
import { flushPromises } from "@vue/test-utils"
import { beforeEach, describe, it } from "vitest"
import type { SettingsSubject } from "./subject"
import SubjectPicker from "./SubjectPicker.vue"
import { clearTeleportedOverlays, menuItem, t } from "../test-helpers"

const TEAM: SettingsSubject = {
	type: "group",
	id: "g1",
	name: "Platform",
	description: "Team, 4 people",
}
const ADA: SettingsSubject = {
	type: "user",
	id: "u1",
	name: "ada",
	description: "ada@oxynote.test",
}
const LINUS: SettingsSubject = {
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
			t("settings.workspace.editors.teams-group"),
			t("settings.workspace.editors.people-group"),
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
		expect(content()?.textContent).toContain(t("settings.teams.no-results"))
	})

	it("says nothing matches when nobody is left to add", async ({ expect }) => {
		const wrapper = await mountPicker([])
		await openPicker(wrapper)

		expect(content()?.textContent).toContain(t("settings.teams.no-results"))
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

	it.for([
		{ name: "aligns the list to the trigger's end", fill: false, align: "end" },
		{
			name: "aligns a filling list to the trigger's start",
			fill: true,
			align: "start",
		},
	])("$name", async ({ fill, align }, { expect }) => {
		const wrapper = await mountPicker([ADA], fill)
		await openPicker(wrapper)

		expect(content()?.getAttribute("data-align")).toBe(align)
	})
})

async function mountPicker(subjects: SettingsSubject[], fill = false) {
	return await mountSuspended(SubjectPicker, {
		props: { subjects: subjects, placeholder: "Search", fill: fill },
		slots: { default: () => h("button", { type: "button" }, "Add") },
	})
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
