import { flushPromises } from "@vue/test-utils"
import { beforeEach, describe, it } from "vitest"
import AppSidebarHeader from "./AppSidebarHeader.vue"
import { clearQueryCache } from "~/composables/api/test-helpers"
import {
	clearTeleportedOverlays,
	menuItem,
	mountUnderSidebarProvider,
	seedAuthOrganization,
	seedAuthSession,
	t,
} from "./test-helpers"

const AVATAR = { src: "", alt: "Logo", seed: "org-1" }

function mountHeader(workspaceName: string | null) {
	return mountUnderSidebarProvider(AppSidebarHeader, {
		props: { workspaceName: workspaceName, avatar: AVATAR },
	})
}

// the dropdown body is teleported into the shared <body>, and the colour
// theme and the auth cache are app-wide state every mount in the file sees
describe("<AppSidebarHeader>", { concurrent: false }, () => {
	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		useAppearance().changeColorTheme("auto")
	})

	it("shows the workspace name", async ({ expect }) => {
		const wrapper = await mountHeader("Acme Corp")

		expect(wrapper.text()).toContain("Acme Corp")
	})

	it("falls back to a placeholder name when the workspace has none", async ({
		expect,
	}) => {
		const wrapper = await mountHeader(null)

		expect(wrapper.text()).toContain(t("sidebar.default-workspace-name"))
	})

	it("shows the workspace's default avatar while the logo has no source", async ({
		expect,
	}) => {
		const wrapper = await mountHeader("Acme Corp")
		await flushPromises()

		expect(
			wrapper.get("[data-slot='avatar-fallback'] img").attributes("src"),
		).toBe(defaultAvatar("organization", "org-1"))
	})

	it("asks for a new document when the compose action is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountHeader("Acme Corp")
		const header = wrapper.findComponent(AppSidebarHeader)
		await header.get("[data-sidebar='menu-action']").trigger("click")

		expect(header.emitted("create-new-item")).toHaveLength(1)
	})

	it("offers a viewer no compose action", async ({ expect }) => {
		seedAuthSession({ id: "u1" })
		seedAuthOrganization({ members: [{ userId: "u1", role: "viewer" }] })
		const wrapper = await mountHeader("Acme Corp")

		expect(wrapper.find("[data-sidebar='menu-action']").exists()).toBe(false)
	})

	it("keeps the menu closed until the workspace button is pressed", async ({
		expect,
	}) => {
		await mountHeader("Acme Corp")

		expect(
			document.body.querySelector("[data-slot='dropdown-menu-content']"),
		).toBeNull()
	})

	it("opens the workspace menu when the button is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountHeader("Acme Corp")
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

		expect(
			document.body.querySelector("[data-slot='dropdown-menu-content']"),
		).not.toBeNull()
	})

	it("asks to open settings from the menu", async ({ expect }) => {
		const wrapper = await mountHeader("Acme Corp")
		const header = wrapper.findComponent(AppSidebarHeader)
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

		menuItem(t("sidebar.header.settings")).click()
		await nextTick()

		expect(header.emitted("open-settings")).toHaveLength(1)
	})

	it("asks to open the import dialog from the menu", async ({ expect }) => {
		const wrapper = await mountHeader("Acme Corp")
		const header = wrapper.findComponent(AppSidebarHeader)
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

		menuItem(t("sidebar.header.import")).click()
		await nextTick()

		expect(header.emitted("open-import")).toHaveLength(1)
	})

	it("offers a viewer no import item", async ({ expect }) => {
		seedAuthSession({ id: "u1" })
		seedAuthOrganization({ members: [{ userId: "u1", role: "viewer" }] })
		const wrapper = await mountHeader("Acme Corp")
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

		expect(() => menuItem(t("sidebar.header.import"))).toThrow()
	})

	it("asks to log out from the menu", async ({ expect }) => {
		const wrapper = await mountHeader("Acme Corp")
		const header = wrapper.findComponent(AppSidebarHeader)
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

		menuItem(t("sidebar.header.log-out")).click()
		await nextTick()

		expect(header.emitted("log-out")).toHaveLength(1)
	})

	it.for([
		{ label: "sidebar.header.appearance.light", expected: "light" },
		{ label: "sidebar.header.appearance.dark", expected: "dark" },
	] as const)(
		"switches the colour theme to $expected from the menu",
		async ({ label, expected }, { expect }) => {
			const wrapper = await mountHeader("Acme Corp")
			await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")
			await openAppearanceSubMenu()

			menuItem(t(label)).click()
			await nextTick()

			expect(useAppearance().color.value.system).toBe(false)
			expect(useAppearance().color.value.theme).toBe(expected)
		},
	)

	it("switches the colour theme back to the system setting", async ({
		expect,
	}) => {
		useAppearance().changeColorTheme("dark")
		const wrapper = await mountHeader("Acme Corp")
		await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")
		await openAppearanceSubMenu()

		menuItem(t("sidebar.header.appearance.auto")).click()
		await nextTick()

		expect(useAppearance().color.value.system).toBe(true)
	})
})

async function openAppearanceSubMenu() {
	menuItem(t("sidebar.header.appearance.title")).click()
	await nextTick()
	await nextTick()
}
