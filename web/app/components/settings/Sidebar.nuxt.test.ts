import { afterEach, describe, it } from "vitest"
import type { SettingsNavGroup, SettingsPageID } from "./pages"
import Sidebar from "./Sidebar.vue"
import {
	findButtonByText,
	mountUnderDialogRoot,
	renderedIconNames,
	t,
} from "../test-helpers"

const GROUPS: SettingsNavGroup[] = [
	{
		title: "Personal group",
		pages: [{ id: "profile", title: "Own page", icon: "lucide:user-round" }],
	},
	{
		title: "Shared group",
		pages: [
			{ id: "general", title: "Basics page", icon: "lucide:settings" },
			{ id: "members", title: "People page", icon: "lucide:users-round" },
		],
	},
]

// the app version sits in the runtime config that every mount shares
describe("<Sidebar>", { concurrent: false }, () => {
	afterEach(() => {
		useRuntimeConfig().public.appVersion = ""
	})

	it("titles the navigation as the settings dialog", async ({ expect }) => {
		const wrapper = await mountSidebar()

		expect(wrapper.get("[data-slot='dialog-title']").text()).toBe(
			t("settings.title"),
		)
	})

	it("lists every group's pages under the group's title", async ({
		expect,
	}) => {
		const wrapper = await mountSidebar()

		expect(
			wrapper.findAll("[data-slot='sidebar-group']").map((group) => ({
				title: group.get("[data-slot='sidebar-group-label']").text(),
				pages: group.findAll("button").map((page) => page.text()),
			})),
		).toEqual(
			GROUPS.map((group) => ({
				title: group.title,
				pages: group.pages.map((page) => page.title),
			})),
		)
	})

	it("shows every page's icon", async ({ expect }) => {
		const wrapper = await mountSidebar()

		expect(renderedIconNames(wrapper)).toEqual([
			"lucide:user-round",
			"lucide:settings",
			"lucide:users-round",
		])
	})

	it("marks the active page as the current one", async ({ expect }) => {
		const wrapper = await mountSidebar("general")

		const pages = wrapper.findAll("button")
		expect
			.soft(pages.map((page) => page.attributes("aria-current")))
			.toEqual([undefined, "page", undefined])
		expect
			.soft(pages.map((page) => page.attributes("data-active")))
			.toEqual(["false", "true", "false"])
	})

	it("marks no page when none is active", async ({ expect }) => {
		const wrapper = await mountSidebar(null)

		const pages = wrapper.findAll("button")
		expect
			.soft(pages.map((page) => page.attributes("aria-current")))
			.toEqual([undefined, undefined, undefined])
		expect
			.soft(pages.map((page) => page.attributes("data-active")))
			.toEqual(["false", "false", "false"])
	})

	it("emits select with the id of the clicked page", async ({ expect }) => {
		const wrapper = await mountSidebar()

		await findButtonByText(wrapper, "People page").trigger("click")

		expect(wrapper.emitted("select")).toEqual([["members"]])
	})

	it("shows the version on a build that has one", async ({ expect }) => {
		useRuntimeConfig().public.appVersion = "1.2.3"

		const wrapper = await mountSidebar()

		expect(wrapper.text()).toContain(
			t("settings.version", { version: "1.2.3" }),
		)
	})

	it("leaves the version out on a build without one", async ({ expect }) => {
		useRuntimeConfig().public.appVersion = ""

		const wrapper = await mountSidebar()

		expect(wrapper.text()).not.toContain(
			t("settings.version", { version: "" }).trim(),
		)
	})
})

function mountSidebar(activePage: SettingsPageID | null = "profile") {
	return mountUnderDialogRoot(Sidebar, {
		props: { groups: GROUPS, activePage: activePage },
	})
}
