import { mountSuspended } from "@nuxt/test-utils/runtime"
import { beforeEach, describe, it } from "vitest"
import Page from "./Page.vue"
import { findButtonByText, stubViewportMatches, t } from "../test-helpers"

const TITLE = "Page under test"
const DESCRIPTION = "What the page under test holds"
const ACTION = "Page action"
const CONTENT = "Page content"
const BACK_LABEL = "Parent page"

// the viewport stub replaces a global that every mount reads
describe("<Page>", { concurrent: false }, () => {
	describe("on a wide screen", { concurrent: false }, () => {
		beforeEach(() => {
			stubViewportMatches(true)
		})

		it("shows the description under the title", async ({ expect }) => {
			const wrapper = await mountPage()

			expect.soft(wrapper.get("h2").text()).toBe(TITLE)
			expect.soft(wrapper.get("h2 + p").text()).toBe(DESCRIPTION)
		})

		it("shows the action in the header, outside the scrolling body", async ({
			expect,
		}) => {
			const wrapper = await mountPage()

			expect.soft(findButtonByText(wrapper, ACTION).exists()).toBe(true)
			expect.soft(scrollingBodyTexts(wrapper)).toEqual([CONTENT])
		})

		it("has no back button", async ({ expect }) => {
			const wrapper = await mountPage()

			expect
				.soft(wrapper.text())
				.not.toContain(t("settings.back-button-screen-reader-hint"))
			expect.soft(wrapper.find("h2").element.previousElementSibling).toBeNull()
		})

		it("links back to the parent page above the title", async ({ expect }) => {
			const wrapper = await mountPage({ action: true, backLabel: BACK_LABEL })

			const back = findButtonByText(wrapper, BACK_LABEL)
			expect
				.soft(back.element.nextElementSibling?.textContent.trim())
				.toBe(TITLE)
			expect.soft(wrapper.get("h2").text()).toBe(TITLE)
		})

		it("emits back when the link to the parent page is clicked", async ({
			expect,
		}) => {
			const wrapper = await mountPage({ action: true, backLabel: BACK_LABEL })
			await findButtonByText(wrapper, BACK_LABEL).trigger("click")

			expect(wrapper.emitted("back")).toEqual([[]])
		})
	})

	describe("on a narrow screen", { concurrent: false }, () => {
		beforeEach(() => {
			stubViewportMatches(false)
		})

		it("shows a back button before the title", async ({ expect }) => {
			const wrapper = await mountPage()

			const back = findButtonByText(
				wrapper,
				t("settings.back-button-screen-reader-hint"),
			)
			expect
				.soft(back.element.nextElementSibling?.textContent.trim())
				.toBe(TITLE)
			expect.soft(wrapper.get("h2").text()).toBe(TITLE)
		})

		it("opens the scrolling body with the description, then the action, then the content", async ({
			expect,
		}) => {
			const wrapper = await mountPage()

			expect(scrollingBodyTexts(wrapper)).toEqual([
				DESCRIPTION,
				ACTION,
				CONTENT,
			])
		})

		it("leaves the action row out when no action is given", async ({
			expect,
		}) => {
			const wrapper = await mountPage({ action: false })

			expect(scrollingBodyTexts(wrapper)).toEqual([DESCRIPTION, CONTENT])
		})

		it("keeps only the back button when the page names its parent", async ({
			expect,
		}) => {
			const wrapper = await mountPage({ action: true, backLabel: BACK_LABEL })

			const back = findButtonByText(
				wrapper,
				t("settings.back-button-screen-reader-hint"),
			)
			expect
				.soft(back.element.nextElementSibling?.textContent.trim())
				.toBe(TITLE)
			expect.soft(wrapper.text()).not.toContain(BACK_LABEL)
		})

		it("emits back when the back button is clicked", async ({ expect }) => {
			const wrapper = await mountPage()
			await findButtonByText(
				wrapper,
				t("settings.back-button-screen-reader-hint"),
			).trigger("click")

			expect(wrapper.emitted("back")).toEqual([[]])
		})
	})
})

function mountPage(
	options: { action: boolean; backLabel?: string } = { action: true },
) {
	return mountSuspended(Page, {
		props: {
			title: TITLE,
			description: DESCRIPTION,
			backLabel: options.backLabel,
		},
		slots: {
			default: () => h("section", CONTENT),
			...(options.action
				? { action: () => h("button", { type: "button" }, ACTION) }
				: {}),
		},
	})
}

// the text of each direct child of the scrolling body, top to bottom
function scrollingBodyTexts(wrapper: Awaited<ReturnType<typeof mountPage>>) {
	return Array.from(wrapper.get(".overflow-y-auto").element.children).map(
		(child) => child.textContent.trim(),
	)
}
