import { expect, test, type Page } from "@playwright/test"
import { coreURL } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import { BASE_URL } from "../helpers/config"
import { t } from "../helpers/i18n"
import { visit } from "../helpers/page"
import { memberRow, openSettings, openSettingsPage } from "../helpers/settings"
import { signUpWithWorkspace } from "../helpers/workspace"

interface AccessGroup {
	id: string
	name: string
	userIds: string[]
}

// the web app has no access group page yet, so these tests drive core's
// routes directly.
async function userId(page: Page): Promise<string> {
	const response = await page.request.get(
		`${BASE_URL}/auth-realtime/api/auth/get-session`,
	)
	expect(response.ok()).toBe(true)

	const { user } = (await response.json()) as { user: { id: string } }

	return user.id
}

async function createGroup(page: Page, name: string): Promise<string> {
	const response = await page.request.post(coreURL("/api/access-groups"), {
		data: { name },
	})
	expect(response.status()).toBe(201)

	const { id } = (await response.json()) as AccessGroup

	return id
}

async function setMembers(
	page: Page,
	groupId: string,
	userIds: string[],
): Promise<void> {
	const response = await page.request.put(
		coreURL(`/api/access-groups/${groupId}/members`),
		{ data: { userIds } },
	)
	expect(response.status()).toBe(204)
}

async function groups(page: Page): Promise<AccessGroup[]> {
	const response = await page.request.get(coreURL("/api/access-groups"))
	expect(response.ok()).toBe(true)

	const body = (await response.json()) as AccessGroup[]

	return body.map(({ id, name, userIds }) => ({ id, name, userIds }))
}

test.describe("access groups", () => {
	// every test runs two signups, two email verifications, an invitation
	// and its acceptance before the first assertion.
	test.beforeEach(() => {
		test.slow()
	})

	test("lists a member in every group the admin adds them to", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const memberId = await userId(member.page)
		const writers = await createGroup(page, "Writers")
		const reviewers = await createGroup(page, "Reviewers")

		await setMembers(page, writers, [memberId])
		await setMembers(page, reviewers, [memberId])

		const expected = [
			{ id: reviewers, name: "Reviewers", userIds: [memberId] },
			{ id: writers, name: "Writers", userIds: [memberId] },
		]
		expect(await groups(page)).toEqual(expected)
		expect(await groups(member.page)).toEqual(expected)

		await member.context.close()
	})

	test("drops a removed member from their groups", async ({
		page,
		request,
		browser,
	}) => {
		const { workspace } = await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const memberId = await userId(member.page)
		const writers = await createGroup(page, "Writers")
		await setMembers(page, writers, [memberId])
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
		expect(await groups(page)).toEqual([
			{ id: writers, name: "Writers", userIds: [] },
		])

		await member.context.close()
	})
})
