import { expect, test, type Page } from "@playwright/test"
import { createGroup, PNG, putGroupImage, setMembers } from "../helpers/access"
import { coreURL, documentId, userId } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import { t } from "../helpers/i18n"
import { visit } from "../helpers/page"
import { memberRow, openSettings, openSettingsPage } from "../helpers/settings"
import { signUpWithWorkspace } from "../helpers/workspace"

interface AccessGroup {
	id: string
	name: string
	userIds: string[]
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

	test("lists a member in every group the owner adds them to", async ({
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

	test("serves a group's image to its organization's members", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const writers = await createGroup(page, "Writers")
		const upload = await putGroupImage(page, writers)

		expect(upload.status()).toBe(201)

		const listed = await member.page.request.get(coreURL("/api/access-groups"))
		const [group] = (await listed.json()) as { image: string | null }[]
		expect(group?.image).toBe(upload.headers().location)

		const image = await member.page.request.get(
			coreURL(`/api/access-groups/${writers}/image`),
		)
		expect(image.status()).toBe(200)
		expect(await image.body()).toEqual(PNG)

		await member.context.close()
	})

	test("makes a listed group member a page maintainer", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		const id = documentId(page)
		const ownerId = await userId(page)
		const member = await joinAsSecondUser(browser, page, request)
		const memberId = await userId(member.page)
		const writers = await createGroup(page, "Writers")
		await setMembers(page, writers, [ownerId, memberId])
		const rulesURL = coreURL(`/api/documents/${id}/access/rules`)
		const owner = {
			subject: { type: "user", id: ownerId },
			role: "admin",
			maintainer: false,
		}
		const group = {
			subject: { type: "group", id: writers },
			role: "editor",
			maintainer: true,
			options: { maintainerIds: [memberId] },
		}

		const flagged = await page.request.put(rulesURL, {
			data: { everyone: "viewer", grants: [owner, group] },
		})

		expect(flagged.status()).toBe(400)
		expect(await flagged.json()).toMatchObject({
			code: "document_access.group_maintainers",
		})

		const listed = await page.request.put(rulesURL, {
			data: {
				everyone: "viewer",
				grants: [owner, { ...group, maintainer: false }],
			},
		})

		expect(listed.status()).toBe(204)

		const maintainers = await page.request.get(
			coreURL(`/api/documents/${id}/maintainers`),
		)
		expect(await maintainers.json()).toEqual([memberId])

		// the member is the page's only maintainer, so they stay in the
		// group.
		const removed = await page.request.put(
			coreURL(`/api/access-groups/${writers}/members`),
			{ data: { userIds: [ownerId] } },
		)

		expect(removed.status()).toBe(409)
		expect(await removed.json()).toMatchObject({
			code: "access_group.last_maintainer",
		})
		expect(await groups(page)).toEqual([
			{ id: writers, name: "Writers", userIds: [ownerId, memberId] },
		])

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
