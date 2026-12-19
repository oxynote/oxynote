import { expect, test } from "@playwright/test"
import { joinAsSecondUser } from "../helpers/collaboration"
import { waitForEditor } from "../helpers/editor"
import { t } from "../helpers/i18n"
import { visit } from "../helpers/page"
import {
	makeReviewable,
	mergeDraftIntoMain,
	switchToBranch,
} from "../helpers/review"
import {
	createTagFromHeader,
	expandTag,
	headerTagPill,
	openTagActions,
	openTagVisibility,
	sidebarTag,
	taggedDocument,
} from "../helpers/tags"
import { signUpWithWorkspace } from "../helpers/workspace"

// the name core gives the first page of every workspace
const WELCOME_PAGE = "Welcome to Oxynote!"

test.describe("tags", () => {
	// the flow layers a reload and the review workflow's fork on top of the
	// usual signup-and-workspace setup
	test.beforeEach(() => {
		test.slow()
	})

	test("labels a page's branches and keeps the labels across a reload", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)

		// a fresh workspace comes with three tags, and its welcome page
		// under the first of them
		await expect(sidebarTag(page, "Production")).toBeVisible()
		await expect(sidebarTag(page, "Staging")).toBeVisible()
		await expect(sidebarTag(page, "Incidents")).toBeVisible()
		await expect(headerTagPill(page, "Production")).toBeVisible()
		await expandTag(page, "Production")
		await expect(taggedDocument(page, "Production", WELCOME_PAGE)).toBeVisible()

		await createTagFromHeader(page, "Release")

		await expandTag(page, "Release")
		await expect(taggedDocument(page, "Release", WELCOME_PAGE)).toBeVisible()

		// the tag and its assignment are stored, not held by the page
		await visit(page, page.url())
		await waitForEditor(page)

		await expect(headerTagPill(page, "Release")).toBeVisible()
		await expandTag(page, "Release")
		await expect(taggedDocument(page, "Release", WELCOME_PAGE)).toBeVisible()

		// the draft the review workflow forks off main takes main's tags
		// with it, and main takes the draft's back when the draft is merged
		await makeReviewable(page)
		await switchToBranch(page, "draft")

		await expect(headerTagPill(page, "Release")).toBeVisible()

		await createTagFromHeader(page, "Hotfix")
		await mergeDraftIntoMain(page)

		await expect(headerTagPill(page, "Hotfix")).toBeVisible()
		await expandTag(page, "Hotfix")
		await expect(taggedDocument(page, "Hotfix", WELCOME_PAGE)).toBeVisible()

		// a renamed tag keeps its pages, and the header follows the sidebar
		await openTagActions(page, "Hotfix")
		await page
			.getByRole("menuitem", {
				name: t("sidebar.item-dropdown-menu-buttons.edit-tag"),
			})
			.click()
		await page.getByLabel(t("sidebar.tag-edit-menu.name-label")).fill("Patch")
		await page
			.getByRole("button", { name: t("sidebar.tag-edit-menu.update-button") })
			.click()

		await expect(headerTagPill(page, "Patch")).toBeVisible()
		await expect(headerTagPill(page, "Hotfix")).toBeHidden()
		await expandTag(page, "Patch")
		await expect(taggedDocument(page, "Patch", WELCOME_PAGE)).toBeVisible()

		// hiding is the caller's own view of the sidebar: the page keeps
		// the tag, and the section's visibility menu still lists it
		await openTagActions(page, "Release")
		await page
			.getByRole("menuitem", {
				name: t("sidebar.item-dropdown-menu-buttons.hide-tag"),
			})
			.click()

		await expect(sidebarTag(page, "Release")).toBeHidden()
		await expect(headerTagPill(page, "Release")).toBeVisible()

		await openTagVisibility(page)
		await page.getByRole("menuitem", { name: "Release" }).click()
		await page.keyboard.press("Escape")

		await expect(sidebarTag(page, "Release")).toBeVisible()

		// deleting takes the tag off every page, once confirmed
		await openTagActions(page, "Release")
		await page
			.getByRole("menuitem", {
				name: t("sidebar.item-dropdown-menu-buttons.delete-tag"),
			})
			.click()
		await page
			.getByRole("dialog")
			.getByRole("button", {
				name: t("sidebar.tag-deletion-modal.confirm-button"),
			})
			.click()

		await expect(sidebarTag(page, "Release")).toBeHidden()
		await expect(headerTagPill(page, "Release")).toBeHidden()
	})

	test("shows a teammate the tags a merge brings", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		const other = await joinAsSecondUser(browser, page, request)
		await makeReviewable(page)
		await switchToBranch(page, "draft")
		await createTagFromHeader(page, "Hotfix")
		await expect(sidebarTag(other.page, "Hotfix")).toBeVisible()
		await expect(headerTagPill(other.page, "Hotfix")).toBeHidden()

		await mergeDraftIntoMain(page)

		// the teammate does not reload at any point
		await expect(headerTagPill(other.page, "Hotfix")).toBeVisible()
		await expandTag(other.page, "Hotfix")
		await expect(
			taggedDocument(other.page, "Hotfix", WELCOME_PAGE),
		).toBeVisible()

		await other.context.close()
	})
})
