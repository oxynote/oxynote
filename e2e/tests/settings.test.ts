import { expect, test } from "@playwright/test"
import { newCredentials, submitLoginForm } from "../helpers/auth"
import { joinAsSecondUser } from "../helpers/collaboration"
import {
	contentEditor,
	createDocument,
	documentPersisted,
	sidebarDocument,
	waitForEditor,
} from "../helpers/editor"
import { t } from "../helpers/i18n"
import {
	deliveredTo,
	fetchEmailChangeApprovalLink,
	fetchVerificationLink,
} from "../helpers/mailpit"
import { visit } from "../helpers/page"
import { memberRow, openSettings, openSettingsPage } from "../helpers/settings"
import { signUpWithWorkspace } from "../helpers/workspace"

test.describe("settings", () => {
	test("renames the workspace", async ({ page, request }) => {
		const { workspace } = await signUpWithWorkspace(page, request)

		const dialog = await openSettings(page, workspace.name)
		await openSettingsPage(dialog, t("settings.workspace.general-title"))
		// the name field has no save button — it submits when it loses
		// focus
		const name = dialog.getByPlaceholder(
			t("settings.workspace.name-placeholder"),
			{ exact: true },
		)
		await name.fill("Retitled-Team")
		await name.blur()

		await expect(
			page.getByText(t("settings.workspace.success-messages.name.title")),
		).toBeVisible()

		await page.keyboard.press("Escape")
		await expect(page.getByRole("dialog")).toHaveCount(0)
		await expect(
			page.getByRole("button", { name: "Retitled-Team" }),
		).toBeVisible()
	})

	test("changes the username", async ({ page, request }) => {
		const { workspace } = await signUpWithWorkspace(page, request)
		const url = page.url()

		const dialog = await openSettings(page, workspace.name)
		const username = dialog.getByPlaceholder(
			t("settings.profile.username-placeholder"),
			{ exact: true },
		)
		await username.fill("Fresh-Nickname")
		await username.blur()

		await expect(
			page.getByText(t("settings.profile.success-messages.username.title")),
		).toBeVisible()

		// a reload proves the new name came back from the server rather
		// than lingering in the form
		await page.keyboard.press("Escape")
		await visit(page, url)
		await waitForEditor(page)
		const reopened = await openSettings(page, workspace.name)
		await expect(
			reopened.getByPlaceholder(t("settings.profile.username-placeholder"), {
				exact: true,
			}),
		).toHaveValue("Fresh-Nickname")
	})

	test("keeps saving edits after the password changes", async ({
		page,
		request,
	}) => {
		const { credentials, workspace } = await signUpWithWorkspace(page, request)
		const welcome = page.url()
		await createDocument(page)
		// the editor's realtime connection opens here, under the old session
		await visit(page, welcome)
		await waitForEditor(page)

		const settings = await openSettings(page, workspace.name)
		await settings
			.getByRole("button", {
				name: t("settings.profile.password-change-button"),
			})
			.click()
		const action = page.getByRole("dialog", {
			name: t("settings.action-modals.password-change.title"),
		})
		const newPassword = `${credentials.password}-changed`
		await action
			.getByPlaceholder(
				t(
					"settings.action-modals.password-change.current-password-placeholder",
				),
				{ exact: true },
			)
			.fill(credentials.password)
		await action
			.getByPlaceholder(
				t("settings.action-modals.password-change.new-password-placeholder"),
				{ exact: true },
			)
			.fill(newPassword)
		await action
			.getByPlaceholder(
				t(
					"settings.action-modals.password-change.confirm-password-placeholder",
				),
				{ exact: true },
			)
			.fill(newPassword)
		await action
			.getByRole("button", {
				name: t("settings.action-modals.password-change.submit-button"),
			})
			.click()
		await expect(
			page.getByText(
				t(
					"settings.action-modals.password-change.success-message.changed.title",
				),
			),
		).toBeVisible()
		await page.keyboard.press("Escape")
		await expect(page.getByRole("dialog")).toHaveCount(0)

		// the change replaces the session. A document opened inside the app
		// must reach the realtime service under the new one.
		await sidebarDocument(page, t("editor.new-document-name")).click()
		await expect(page).toHaveURL(/New-Page-[a-z0-9]{20}$/)
		const opened = page.url()
		await waitForEditor(page)
		await contentEditor(page).click()
		await page.keyboard.type("Saved after the change")
		await documentPersisted(page)

		await visit(page, opened)
		await expect(contentEditor(page)).toContainText("Saved after the change")
	})

	test("moves the login to a new address once the old one approves and the new one verifies", async ({
		page,
		browser,
		request,
	}) => {
		const { credentials, workspace } = await signUpWithWorkspace(page, request)
		const newEmail = newCredentials().email

		const settings = await openSettings(page, workspace.name)
		await settings
			.getByRole("button", {
				name: t("settings.profile.email-change-button-screen-reader-hint"),
			})
			.click()
		const action = page.getByRole("dialog", {
			name: t("settings.action-modals.email-change.title"),
		})
		await action
			.getByPlaceholder(
				t("settings.action-modals.email-change.new-email-placeholder"),
			)
			.fill(newEmail)
		await action
			.getByRole("button", {
				name: t("settings.action-modals.email-change.submit-button"),
			})
			.click()
		await expect(
			page.getByText(
				t("settings.action-modals.email-change.success-message.title"),
			),
		).toBeVisible()

		// the old address approves first. The new one hears nothing until
		// then.
		const approval = await fetchEmailChangeApprovalLink(
			request,
			credentials.email,
		)
		expect(await deliveredTo(request, newEmail)).toBe(0)
		await page.goto(approval)

		await page.goto(await fetchVerificationLink(request, newEmail))
		expect(await deliveredTo(request, newEmail)).toBe(1)

		// a browser of its own proves the server took the new address
		const context = await browser.newContext()
		const fresh = await context.newPage()
		await submitLoginForm(fresh, {
			email: newEmail,
			password: credentials.password,
		})
		await expect(fresh).toHaveURL(/-[a-z0-9]{20}$/, { timeout: 15_000 })
		await context.close()
	})

	test("lists a joined teammate among the members", async ({
		page,
		request,
		browser,
	}) => {
		// two signups, a verification each, an invitation and its
		// acceptance run before the first assertion
		test.slow()

		const { credentials, workspace } = await signUpWithWorkspace(page, request)
		const other = await joinAsSecondUser(browser, page, request)

		const dialog = await openSettings(page, workspace.name)
		await openSettingsPage(dialog, t("settings.workspace.members-title"))

		await expect(memberRow(dialog, credentials.email)).toBeVisible()
		await expect(memberRow(dialog, other.credentials.email)).toBeVisible()

		await other.context.close()
	})

	test("shows a pending invitation among the members", async ({
		page,
		request,
	}) => {
		const { workspace } = await signUpWithWorkspace(page, request)
		const invitee = newCredentials()

		const dialog = await openSettings(page, workspace.name)
		await openSettingsPage(dialog, t("settings.workspace.members-title"))
		await page
			.getByRole("button", {
				name: t("settings.workspace.invitation-button"),
				exact: true,
			})
			.click()
		await page
			.getByPlaceholder(
				t("settings.action-modals.workspace-invitation.email-placeholder"),
			)
			.fill(invitee.email)
		await page
			.getByRole("button", {
				name: t("settings.action-modals.workspace-invitation.submit-button"),
			})
			.click()

		await expect(
			page.getByText(
				t("settings.action-modals.workspace-invitation.success-message.title"),
			),
		).toBeVisible()

		const row = memberRow(dialog, invitee.email)
		await expect(row).toBeVisible()
		await expect(
			row.getByText(t("settings.workspace.invited-label")),
		).toBeVisible()
	})
})
