import { expect, test, type Page } from "@playwright/test"
import { createGroup, setMembers } from "../helpers/access"
import { coreURL, userId } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import { signUpWithWorkspace } from "../helpers/workspace"

interface Subject {
	type: "user" | "group"
	id: string
}

interface ResourceManagers {
	resource: string
	managers: Subject[]
	canEdit: boolean
}

// the web app has no manager settings yet, so this test drives core's
// routes directly.
async function setManagers(
	page: Page,
	resource: string,
	managers: Subject[],
): Promise<void> {
	const response = await page.request.put(
		coreURL(`/api/access/resources/${resource}`),
		{ data: { managers } },
	)
	expect(response.status()).toBe(204)
}

async function managers(page: Page): Promise<ResourceManagers[]> {
	const response = await page.request.get(coreURL("/api/access/resources"))
	expect(response.ok()).toBe(true)

	return (await response.json()) as ResourceManagers[]
}

test.describe("resource managers", () => {
	test("lets an owner pick who manages tags and data sources", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const memberId = await userId(member.page)
		const groupId = await createGroup(page, "Writers")

		await setMembers(page, groupId, [memberId])

		const group: Subject = { type: "group", id: groupId }
		const user: Subject = { type: "user", id: memberId }

		await setManagers(page, "tags", [group])
		await setManagers(page, "data-sources", [user])

		expect(await managers(member.page)).toEqual([
			{ resource: "tags", managers: [group], canEdit: true },
			{ resource: "variables", managers: [], canEdit: false },
			{ resource: "data-sources", managers: [user], canEdit: true },
		])
		expect(await managers(page)).toEqual([
			{ resource: "tags", managers: [group], canEdit: true },
			{ resource: "variables", managers: [], canEdit: true },
			{ resource: "data-sources", managers: [user], canEdit: true },
		])

		await member.context.close()
	})
})
