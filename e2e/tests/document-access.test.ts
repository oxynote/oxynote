import { expect, test, type Page } from "@playwright/test"
import { coreURL, documentId, userId } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import { addSubPage } from "../helpers/editor"
import { signUpWithWorkspace } from "../helpers/workspace"

interface Rules {
	sourceDocumentId: string | null
	inherited: boolean
	everyone: string
	grants: {
		subject: { type: string; id: string }
		role: string
		maintainer: boolean
		maintainerIds: string[]
	}[]
	canManage: boolean
}

// the web app has no access rules UI yet, so these tests drive core's
// routes directly.
function rulesURL(id: string): string {
	return coreURL(`/api/documents/${id}/access/rules`)
}

async function rules(page: Page, id: string): Promise<Rules> {
	const response = await page.request.get(rulesURL(id))
	expect(response.ok()).toBe(true)

	return (await response.json()) as Rules
}

test.describe("document access", () => {
	test("lets a document admin manage the rules its pages inherit", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const parentId = documentId(page)
		const member = await joinAsSecondUser(browser, page, request)
		const memberId = await userId(member.page)
		const childId = await addSubPage(page, "Welcome to Oxynote!")
		const admin = {
			subject: { type: "user", id: memberId },
			role: "admin",
			maintainer: true,
			maintainerIds: [],
		}

		const parentRules = await page.request.put(rulesURL(parentId), {
			data: { everyone: "viewer", grants: [admin] },
		})

		expect(parentRules.status()).toBe(204)

		const noMaintainer = await member.page.request.put(rulesURL(parentId), {
			data: { everyone: "viewer", grants: [{ ...admin, maintainer: false }] },
		})

		expect(noMaintainer.status()).toBe(400)
		expect(await noMaintainer.json()).toMatchObject({
			code: "document_access.no_maintainer",
		})
		expect(await rules(member.page, childId)).toEqual({
			sourceDocumentId: parentId,
			inherited: true,
			everyone: "viewer",
			grants: [admin],
			canManage: true,
		})

		const childRules = await member.page.request.put(rulesURL(childId), {
			data: { everyone: "hidden", grants: [admin] },
		})

		expect(childRules.status()).toBe(204)
		expect(await rules(member.page, childId)).toEqual({
			sourceDocumentId: childId,
			inherited: false,
			everyone: "hidden",
			grants: [admin],
			canManage: true,
		})

		const cleared = await member.page.request.delete(rulesURL(childId))

		expect(cleared.status()).toBe(204)
		expect(await rules(member.page, childId)).toMatchObject({
			sourceDocumentId: parentId,
			inherited: true,
		})

		const topLevel = await member.page.request.delete(rulesURL(parentId))

		expect(topLevel.status()).toBe(409)
		expect(await rules(member.page, parentId)).toMatchObject({
			sourceDocumentId: parentId,
			inherited: false,
		})

		await member.context.close()
	})
})
