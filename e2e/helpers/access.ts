import { expect, type Page } from "@playwright/test"
import { coreURL } from "./api"

// the web app has no access group page yet, so tests reach groups through
// core's routes directly.

// createGroup creates an access group as the page's user, who must be an
// admin, and returns its id.
export async function createGroup(page: Page, name: string): Promise<string> {
	const response = await page.request.post(coreURL("/api/access-groups"), {
		data: { name },
	})
	expect(response.status()).toBe(201)

	const { id } = (await response.json()) as { id: string }

	return id
}

// setMembers makes the users the only members of an access group.
export async function setMembers(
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
