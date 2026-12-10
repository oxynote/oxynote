import { expect, test } from "@playwright/test"
import { setEveryone } from "../helpers/access"
import { documentId } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import { addComment, commentPopover } from "../helpers/comments"
import {
	contentEditor,
	createDocument,
	editorText,
	placeCaret,
	waitForEditor,
} from "../helpers/editor"
import { t } from "../helpers/i18n"
import { visit } from "../helpers/page"
import {
	inviteReviewer,
	makeReviewable,
	reviewActions,
	switchToBranch,
} from "../helpers/review"
import { memberRow, openSettings, openSettingsPage } from "../helpers/settings"
import { signUpWithWorkspace } from "../helpers/workspace"

test.describe("page roles", () => {
	// every test runs two signups, two email verifications, an invitation
	// and its acceptance before the first assertion.
	test.beforeEach(() => {
		test.slow()
	})

	test("shows a viewer the document and its comments in a read-only editor", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		await contentEditor(page).click()
		await page.keyboard.type("Written by the editor")
		await addComment(page, "Read this first")
		await setEveryone(page, documentId(page), "viewer")
		const viewer = await joinAsSecondUser(browser, page, request)

		await expect
			.poll(() => editorText(contentEditor(viewer.page)))
			.toBe("Written by the editor")
		await expect(contentEditor(viewer.page)).toHaveAttribute(
			"contenteditable",
			"false",
		)
		await contentEditor(viewer.page).locator(".comment-mark").click()
		await expect(
			commentPopover(viewer.page).getByText("Read this first"),
		).toBeVisible()

		await viewer.context.close()
	})

	test("lets a viewer approve a draft", async ({ page, request, browser }) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		await setEveryone(page, documentId(page), "viewer")
		const viewer = await joinAsSecondUser(browser, page, request)
		// the owner's member list predates the viewer, so a reload picks
		// them up before the reviewer invite looks for them.
		await visit(page, page.url())
		await waitForEditor(page)
		await makeReviewable(page)
		await switchToBranch(page, "draft")
		await inviteReviewer(page, viewer.credentials.email)

		// the viewer's page predates the draft, so it reloads to pick the
		// new branch up before switching to it.
		await visit(viewer.page, viewer.page.url())
		await waitForEditor(viewer.page)
		await switchToBranch(viewer.page, "draft", { readOnly: true })
		await reviewActions(viewer.page)
			.getByRole("button", {
				name: t("editor.name-editor.review-workflow.approve.title"),
				exact: true,
			})
			.click()

		await expect(
			viewer.page.getByText(
				t("editor.name-editor.review-workflow.approve.success"),
			),
		).toBeVisible()

		await viewer.context.close()
	})

	test("turns an editor read-only without a reload when the page's rules change", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const editor = await joinAsSecondUser(browser, page, request)
		await contentEditor(editor.page).click()
		await editor.page.keyboard.type("From the editor")
		await expect
			.poll(() => editorText(contentEditor(page)))
			.toBe("From the editor")

		await setEveryone(page, documentId(page), "viewer")

		// the new rules close the editor's connection. It comes back
		// read-only, and the owner's next change still reaches it.
		await expect(contentEditor(editor.page)).toHaveAttribute(
			"contenteditable",
			"false",
		)
		await placeCaret(
			contentEditor(page)
				.getByRole("paragraph")
				.filter({ hasText: "From the editor" }),
			"end",
		)
		await page.keyboard.type(" and the owner")
		await expect
			.poll(() => editorText(contentEditor(editor.page)))
			.toBe("From the editor and the owner")

		await editor.context.close()
	})
})

test.describe("workspace roles", () => {
	test("lets a member made owner manage the other members", async ({
		page,
		request,
		browser,
	}) => {
		test.slow()
		const { credentials, workspace } = await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		// the owner's member list predates the member, so a reload picks
		// them up.
		await visit(page, page.url())
		const settings = await openSettings(page, workspace.name)
		await openSettingsPage(settings, t("settings.workspace.members-title"))
		const row = memberRow(settings, member.credentials.email)
		await row.getByRole("combobox").click()
		// an option's name is the role followed by its description
		await page
			.getByRole("option", {
				name: new RegExp(`^${t("general.member-roles.owner")}`),
			})
			.click()
		await expect(row).toContainText(t("general.member-roles.owner"))

		// the new owner's member list predates the change, so a reload
		// reads their role again.
		await visit(member.page, member.page.url())
		const memberSettings = await openSettings(member.page, workspace.name)
		await openSettingsPage(
			memberSettings,
			t("settings.workspace.members-title"),
		)

		await expect(
			memberRow(memberSettings, credentials.email).getByRole("combobox"),
		).toBeVisible()

		await member.context.close()
	})
})
