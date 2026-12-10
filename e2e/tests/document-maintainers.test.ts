import { expect, test, type Page } from "@playwright/test"
import { coreURL, documentId, userId } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import {
	contentEditor,
	createDocument,
	documentPersisted,
	waitForEditor,
} from "../helpers/editor"
import { t } from "../helpers/i18n"
import { visit } from "../helpers/page"
import { memberRow, openSettings, openSettingsPage } from "../helpers/settings"
import { signUpWithWorkspace } from "../helpers/workspace"

async function maintainers(page: Page, id: string): Promise<string[]> {
	const response = await page.request.get(
		coreURL(`/api/documents/${id}/maintainers`),
	)
	expect(response.ok()).toBe(true)

	return (await response.json()) as string[]
}

// the inbox does not show this notification yet, so it is read from
// core's list.
async function notificationCodes(page: Page, id: string): Promise<string[]> {
	const response = await page.request.get(
		coreURL("/api/notifications?limit=50&page=1"),
	)
	expect(response.ok()).toBe(true)

	const { notifications } = (await response.json()) as {
		notifications: { code: string; metadata: { documentId?: string } }[]
	}

	return notifications
		.filter((n) => n.metadata.documentId === id)
		.map((n) => n.code)
}

test.describe("document maintainers", () => {
	test("keeps the creator as the only maintainer until an admin adds one", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const ownerId = await userId(page)
		const member = await joinAsSecondUser(browser, page, request)
		const memberId = await userId(member.page)
		await createDocument(member.page)
		const id = documentId(member.page)

		// an edit by someone else does not make them a maintainer.
		await visit(page, member.page.url())
		await waitForEditor(page)
		await contentEditor(page).click()
		await page.keyboard.type("Edited by the owner")
		await documentPersisted(page)

		expect(await maintainers(page, id)).toEqual([memberId])

		const added = await page.request.put(
			coreURL(`/api/documents/${id}/access/rules`),
			{
				data: {
					everyone: "editor",
					grants: [
						{
							subject: { type: "user", id: memberId },
							role: "admin",
							maintainer: true,
						},
						{
							subject: { type: "user", id: ownerId },
							role: "editor",
							maintainer: true,
						},
					],
				},
			},
		)

		expect(added.status()).toBe(204)
		expect(await maintainers(page, id)).toEqual([ownerId, memberId])

		await member.context.close()
	})

	test("tells the owners when a page loses its last maintainer", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		await createDocument(member.page)
		const id = documentId(member.page)

		// the owner's member list predates the member, so a reload picks
		// them up.
		await visit(page, page.url())
		const settings = await openSettings(page, workspace.name)
		await openSettingsPage(settings, t("settings.workspace.members-title"))
		const row = memberRow(settings, member.credentials.email)

		await row
			.getByRole("button", {
				name: t("settings.workspace.members-option-button-screen-reader-hint"),
			})
			.click()
		await page
			.getByRole("menuitem", {
				name: t("settings.workspace.member-options.delete.title"),
			})
			.click()
		const submit = page.getByRole("button", {
			name: t("settings.action-modals.workspace-member-removal.submit-button"),
		})
		await submit.click()

		// the confirm dialog hides the settings dialog, so the row counts as
		// gone while the removal still runs. The dialog closes once the
		// removal has answered.
		await expect(submit).toBeHidden()
		await expect(row).toHaveCount(0)

		// the member was the page's only admin and only maintainer, so the
		// owners hear about both.
		expect(await maintainers(page, id)).toEqual([])
		await expect
			.poll(async () => (await notificationCodes(page, id)).sort())
			.toEqual([
				"notification.document.admin_missing",
				"notification.document.maintainer_missing",
			])

		await member.context.close()
	})
})
