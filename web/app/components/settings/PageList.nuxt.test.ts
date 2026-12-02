import { afterEach, describe, it } from "vitest"
import PageList from "./PageList.vue"
import type { SettingsNavGroup } from "./pages"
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
describe("<PageList>", { concurrent: false }, () => {
	afterEach(() => {
		useRuntimeConfig().public.appVersion = ""
	})

	it("titles the list as the settings dialog", async ({ expect }) => {
		const wrapper = await mountList()

		expect(wrapper.get("[data-slot='dialog-title']").text()).toBe(
			t("settings.title"),
		)
	})

	it("lists every group's pages under the group's label", async ({
		expect,
	}) => {
		const wrapper = await mountList()

		expect(
			wrapper.findAll("h3").map((label) => ({
				title: label.text(),
				pages: pagesUnder(label.element),
			})),
		).toEqual(
			GROUPS.map((group) => ({
				title: group.title,
				pages: group.pages.map((page) => page.title),
			})),
		)
	})

	it("shows every page's icon before an arrow into the page", async ({
		expect,
	}) => {
		const wrapper = await mountList()

		expect(renderedIconNames(wrapper)).toEqual([
			"lucide:user-round",
			"mingcute:right-line",
			"lucide:settings",
			"mingcute:right-line",
			"lucide:users-round",
			"mingcute:right-line",
		])
	})

	it("emits select with the id of the clicked page", async ({ expect }) => {
		const wrapper = await mountList()

		await findButtonByText(wrapper, "People page").trigger("click")

		expect(wrapper.emitted("select")).toEqual([["members"]])
	})

	it("shows the version on a build that has one", async ({ expect }) => {
		useRuntimeConfig().public.appVersion = "1.2.3"

		const wrapper = await mountList()

		expect(wrapper.text()).toContain(
			t("settings.version", { version: "1.2.3" }),
		)
	})

	it("leaves the version out on a build without one", async ({ expect }) => {
		useRuntimeConfig().public.appVersion = ""

		const wrapper = await mountList()

		expect(wrapper.text()).not.toContain(
			t("settings.version", { version: "" }).trim(),
		)
	})
})

function mountList() {
	return mountUnderDialogRoot(PageList, { props: { groups: GROUPS } })
}

// a group's pages sit in the box that follows the row holding its label
function pagesUnder(label: Element) {
	return Array.from(
		label.parentElement?.nextElementSibling?.querySelectorAll("button") ?? [],
	).map((page) => page.textContent.trim())
}
