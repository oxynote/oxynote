import { randomUUID } from "node:crypto"
import { expect, test, type Page } from "@playwright/test"
import { createGroup, putGroupImage, setEveryone } from "../helpers/access"
import {
	coreURL,
	defaultBranchId,
	documentId,
	sessionCookie,
	userId,
} from "../helpers/api"
import {
	newCredentials,
	signUpAndVerify,
	submitLoginForm,
} from "../helpers/auth"
import { inviteTeamMember, joinAsSecondUser } from "../helpers/collaboration"
import { addSubPage, titleEditor, waitForEditor } from "../helpers/editor"
import { t } from "../helpers/i18n"
import {
	authorizeMCPClient,
	connectMCPClient,
	documentResourceURI,
	grantMCPClient,
	openMCPClientAction,
	refreshMCPClient,
	registerMCPClient,
	type MCPTokens,
} from "../helpers/mcp"
import { visit } from "../helpers/page"
import { documentAccepted } from "../helpers/realtime"
import { memberRow, openSettings, openSettingsPage } from "../helpers/settings"
import {
	signUpWithSeparateWorkspace,
	signUpWithWorkspace,
} from "../helpers/workspace"

// listedIn reports which of the user's page lists name the document.
async function listedIn(
	page: Page,
	id: string,
	word: string,
): Promise<{ tree: boolean; search: boolean; recent: boolean }> {
	const names = async (path: string): Promise<boolean> => {
		const response = await page.request.get(coreURL(path))
		expect(response.ok()).toBe(true)

		return (await response.text()).includes(id)
	}

	const [tree, search, recent] = await Promise.all([
		names("/api/documents/tree"),
		names(`/api/documents/search?q=${word}`),
		names("/api/documents/recent"),
	])

	return { tree, search, recent }
}

test.describe("access", () => {
	test("keeps another workspace's document out of the api", async ({
		page,
		request,
		browser,
	}) => {
		// two independent tenants, each paying a signup, a verification, a
		// login and a workspace creation before the first assertion
		test.slow()

		await signUpWithWorkspace(page, request)

		const other = await signUpWithSeparateWorkspace(browser, request)
		const foreign = documentId(other.page)

		// page.request carries the first user's own session cookies, so
		// this is their browser asking core for a document belonging to a
		// workspace they have never been a member of
		const branches = await page.request.get(
			coreURL(`/api/documents/${foreign}/branches`),
		)
		// a document another workspace owns is answered exactly as one that
		// does not exist. Both of these are list queries, so without the
		// check the organization filter would simply match nothing and the
		// denial would arrive as an empty success
		expect(branches.status()).toBe(404)

		const maintainers = await page.request.get(
			coreURL(`/api/documents/${foreign}/maintainers`),
		)
		expect(maintainers.status()).toBe(404)

		await other.context.close()
	})

	test("leaves another workspace's document intact after a delete attempt", async ({
		page,
		request,
		browser,
	}) => {
		test.slow()

		await signUpWithWorkspace(page, request)

		const other = await signUpWithSeparateWorkspace(browser, request)
		const foreign = documentId(other.page)
		const foreignUrl = other.page.url()

		const deletion = await page.request.delete(
			coreURL(`/api/documents/${foreign}`),
		)
		expect(deletion.status()).toBe(404)

		// the owner reloads: a deletion that had gone through would leave
		// them redirected away from a document that no longer exists
		await visit(other.page, foreignUrl)
		await expect(other.page).toHaveURL(foreignUrl)
		await waitForEditor(other.page)

		await other.context.close()
	})

	test("refuses a revoked invitation", async ({ page, request, browser }) => {
		// a signup and verification on each side, plus an invitation sent
		// and withdrawn between them
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const invitee = newCredentials()
		const inviteLink = await inviteTeamMember(page, request, invitee.email)

		// withdraw it before it is ever used. A pending invitation is
		// listed among the members, so it is revoked from the options of
		// its row
		const settings = await openSettings(page, workspace.name)
		await openSettingsPage(settings, t("settings.workspace.members-title"))
		const row = memberRow(settings, invitee.email)
		await expect(row).toContainText(t("settings.workspace.invited-label"))
		await row
			.getByRole("button", {
				name: t("settings.workspace.members-option-button-screen-reader-hint"),
			})
			.click()
		await page
			.getByRole("menuitem", {
				name: t("settings.workspace.member-options.revoke.title"),
			})
			.click()
		await page
			.getByRole("button", {
				name: t(
					"settings.action-modals.workspace-invitation-revocation.submit-button",
				),
			})
			.click()
		await expect(row).toHaveCount(0)

		// the invitee still holds the emailed link, and it is the server
		// that has to refuse it
		const context = await browser.newContext()
		const joiner = await context.newPage()
		await signUpAndVerify(joiner, request, invitee)
		await submitLoginForm(joiner, invitee)
		await expect(joiner).toHaveURL(/\/welcome$/, { timeout: 15_000 })

		await visit(joiner, inviteLink)
		await joiner
			.getByRole("button", {
				name: t("onboarding.accept-invite.accept-button"),
			})
			.click()

		await expect(
			joiner.getByText(t("onboarding.accept-invite.errors.accept-failed")),
		).toBeVisible()
		await expect(joiner).toHaveURL(/\/accept-invite\?/)

		await context.close()
	})

	test("rejects a session that has been signed out", async ({
		page,
		request,
	}) => {
		const { workspace } = await signUpWithWorkspace(page, request)

		// captured while the session is still live. Signing out clears the
		// browser's copy, and the point of the case is that the server
		// refuses the cookie even when a caller still holds one
		const cookie = await sessionCookie(page)

		const before = await request.get(coreURL("/api/capabilities"), {
			headers: { cookie },
		})
		expect(before.status()).toBe(200)

		await page.getByRole("button", { name: workspace.name }).click()
		await page
			.getByRole("menuitem", { name: t("sidebar.header.log-out") })
			.click()
		// the query string is deliberately not pinned: logging out can
		// land on /login or on /login?next=..., depending on whether the
		// route guard or the sign-out redirect gets there first, and
		// which one wins says nothing about the refusal this case is
		// about. What follows is the assertion that matters.
		await expect(page).toHaveURL(/\/login(\?|$)/, { timeout: 15_000 })

		const after = await request.get(coreURL("/api/capabilities"), {
			headers: { cookie },
		})
		expect(after.status()).toBe(401)
	})

	test("keeps another workspace's document off the realtime socket", async ({
		page,
		request,
		browser,
	}) => {
		test.slow()

		await signUpWithWorkspace(page, request)
		const own = documentId(page)

		const other = await signUpWithSeparateWorkspace(browser, request)
		const foreign = documentId(other.page)

		// the control. If the probe cannot get into a document the user
		// does own, the rejection below would prove nothing about
		// authorization and everything about a broken probe
		expect(await documentAccepted(page, `${own}-default`)).toBe(true)

		// the same browser, the same session, asking for a document in a
		// workspace it has never been a member of. A document id is all
		// this takes, and every workspace shows its own in the address
		// bar of every page
		expect(await documentAccepted(page, `${foreign}-default`)).toBe(false)

		await other.context.close()
	})

	test("lists only the granting workspace's documents over mcp", async ({
		page,
		request,
		browser,
	}) => {
		// two tenants, plus a registration, a consent and a token
		// exchange on top of the usual setup
		test.slow()

		await signUpWithWorkspace(page, request)
		const own = documentId(page)
		const ownBranch = await defaultBranchId(page, own)

		const other = await signUpWithSeparateWorkspace(browser, request)
		const foreign = documentId(other.page)
		const foreignBranch = await defaultBranchId(other.page, foreign)

		const client = await connectMCPClient(
			await authorizeMCPClient(page, request),
		)
		const { resources } = await client.listResources()
		const uris = resources.map((resource) => resource.uri)

		// the token was granted by a user of the first workspace, so the
		// organization it is bound to is the only one it can see
		expect(uris).toContain(documentResourceURI(own, ownBranch))
		expect(uris).not.toContain(documentResourceURI(foreign, foreignBranch))

		await client.close()
		await other.context.close()
	})

	test("keeps a removed mcp client's old tokens dead after a new approval", async ({
		page,
		request,
	}) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const scope = "documents:read offline_access"
		const clientId = await registerMCPClient(request)
		const removed = await grantMCPClient(page, request, clientId, scope)
		const refreshed = await refreshMCPClient(
			request,
			clientId,
			removed.refresh_token ?? "",
		)
		expect(refreshed.ok()).toBe(true)

		// the control: the refreshed token works until the client is removed
		const latest = (await refreshed.json()) as MCPTokens
		const before = await connectMCPClient(latest.access_token)
		await before.close()

		await visit(page, home)
		const removal = await openMCPClientAction(page, workspace.name, "removal")
		await removal
			.getByRole("button", {
				name: t("settings.action-modals.mcp-client-removal.submit-button"),
			})
			.click()
		await expect(page.getByText(t("settings.mcp.no-clients"))).toBeVisible()

		const renewed = await grantMCPClient(page, request, clientId, scope)
		const client = await connectMCPClient(renewed.access_token)
		await client.close()

		await expect(connectMCPClient(latest.access_token)).rejects.toThrow()
		const refusal = await refreshMCPClient(
			request,
			clientId,
			latest.refresh_token ?? "",
		)
		expect(refusal.status()).toBe(400)
		expect(await refusal.json()).toMatchObject({ error: "invalid_grant" })
	})

	test("keeps a member's mcp client out of the owner's reach", async ({
		page,
		request,
		browser,
	}) => {
		test.slow()

		await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const clientId = await registerMCPClient(request)
		await grantMCPClient(member.page, request, clientId, "documents:read")

		const listed = async (user: Page): Promise<string[]> => {
			const response = await user.request.get(coreURL("/api/mcp-clients/self"))
			expect(response.ok()).toBe(true)
			const clients = (await response.json()) as { id: string }[]

			return clients.map((client) => client.id)
		}
		const rename = async (user: Page): Promise<number> => {
			const response = await user.request.put(
				coreURL(`/api/mcp-clients/${clientId}`),
				{
					data: {
						name: "Renamed",
						permissions: {
							documents: "read",
							tags: "read",
							variables: "read",
							hooks: "read",
							dataSources: "off",
						},
					},
				},
			)

			return response.status()
		}

		// the control: the member who approved the client can do both
		expect(await listed(member.page)).toEqual([clientId])
		expect(await rename(member.page)).toBe(204)

		expect(await listed(page)).toEqual([])
		expect(await rename(page)).toBe(404)

		await member.context.close()
	})

	test("refuses to read another workspace's document over mcp", async ({
		page,
		request,
		browser,
	}) => {
		test.slow()

		await signUpWithWorkspace(page, request)
		const own = documentId(page)
		const ownBranch = await defaultBranchId(page, own)

		const other = await signUpWithSeparateWorkspace(browser, request)
		const foreign = documentId(other.page)
		const foreignBranch = await defaultBranchId(other.page, foreign)

		const client = await connectMCPClient(
			await authorizeMCPClient(page, request),
		)

		// the control: the same call on the token's own document has to
		// come back, or the refusal below would say nothing about
		// scoping and everything about a read that never works
		const readable = await client.readResource({
			uri: documentResourceURI(own, ownBranch),
		})
		expect(readable.contents).not.toHaveLength(0)

		// named directly rather than picked off the listing: a scoped
		// listing is no protection if the read behind it answers for
		// any id it is handed
		await expect(
			client.readResource({
				uri: documentResourceURI(foreign, foreignBranch),
			}),
		).rejects.toThrow()

		await client.close()
		await other.context.close()
	})

	test("hides a document from a member its rules hide it from", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const id = documentId(page)
		const member = await joinAsSecondUser(browser, page, request)

		await setEveryone(page, id, "hidden")

		// a hidden document is answered exactly as one that does not
		// exist
		const branches = await member.page.request.get(
			coreURL(`/api/documents/${id}/branches`),
		)
		expect(branches.status()).toBe(404)

		await member.context.close()
	})

	test("keeps a hidden page out of a member's tree, search and recent pages", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		const word = `hidden${randomUUID().slice(0, 8)}`

		await signUpWithWorkspace(page, request)
		await titleEditor(page).click()
		await page.keyboard.press("ControlOrMeta+A")
		await page.keyboard.type(word)
		await expect(page).toHaveURL(new RegExp(`${word}-[a-z0-9]{20}$`))
		const id = documentId(page)
		// the member opens the page, which puts it in their recent pages
		const member = await joinAsSecondUser(browser, page, request)

		await expect
			.poll(() => listedIn(member.page, id, word), {
				message: "every list names the page before it is hidden",
			})
			.toEqual({ tree: true, search: true, recent: true })

		await setEveryone(page, id, "hidden")

		expect(await listedIn(member.page, id, word)).toEqual({
			tree: false,
			search: false,
			recent: false,
		})

		await member.context.close()
	})

	test("shows a member the name of the hidden parent of a page they can view", async ({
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
		const childId = await addSubPage(page, "Welcome to Oxynote!")

		await setEveryone(page, parentId, "hidden")
		await setEveryone(page, childId, "viewer")

		const tree = await member.page.request.get(coreURL("/api/documents/tree"))

		expect(await tree.json()).toMatchObject([
			{
				id: parentId,
				documentName: "Welcome to Oxynote!",
				defaultBranchId: null,
				role: "hidden",
				children: [{ id: childId, role: "viewer" }],
			},
		])

		const branches = await member.page.request.get(
			coreURL(`/api/documents/${parentId}/branches`),
		)

		expect(branches.status()).toBe(404)

		await member.context.close()
	})

	test("refuses a tag from a member who does not manage tags", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const response = await member.page.request.post(coreURL("/api/tags"), {
			data: { name: "Runbooks" },
		})

		expect(response.status()).toBe(403)
		expect(await response.json()).toMatchObject({
			code: "resource_access.forbidden",
		})

		await member.context.close()
	})

	test("refuses an access group from a member who is not an owner", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const response = await member.page.request.post(
			coreURL("/api/access-groups"),
			{ data: { name: "Writers" } },
		)

		expect(response.status()).toBe(403)
		const groups = await page.request.get(coreURL("/api/access-groups"))
		expect(await groups.json()).toEqual([])

		await member.context.close()
	})

	test("refuses a group image from a member who is not an owner", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const member = await joinAsSecondUser(browser, page, request)
		const writers = await createGroup(page, "Writers")
		const response = await putGroupImage(member.page, writers)

		expect(response.status()).toBe(403)
		const groups = await page.request.get(coreURL("/api/access-groups"))
		expect(await groups.json()).toMatchObject([{ id: writers, image: null }])

		await member.context.close()
	})

	test("refuses resource managers from a member who is not an owner", async ({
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
		const response = await member.page.request.put(
			coreURL("/api/access/resources/tags"),
			{ data: { managers: [{ type: "user", id: memberId }] } },
		)

		expect(response.status()).toBe(403)
		const managers = await page.request.get(coreURL("/api/access/resources"))
		expect(await managers.json()).toContainEqual({
			resource: "tags",
			managers: [],
			canEdit: true,
		})

		await member.context.close()
	})

	test("refuses access rules from a member who is not an admin of the document", async ({
		page,
		request,
		browser,
	}) => {
		// two signups and verifications, plus an invitation and its
		// acceptance
		test.slow()

		await signUpWithWorkspace(page, request)
		const id = documentId(page)
		const member = await joinAsSecondUser(browser, page, request)
		const memberId = await userId(member.page)
		const response = await member.page.request.put(
			coreURL(`/api/documents/${id}/access/rules`),
			{
				data: {
					everyone: "hidden",
					grants: [
						{
							subject: { type: "user", id: memberId },
							role: "admin",
							maintainer: true,
						},
					],
				},
			},
		)

		expect(response.status()).toBe(403)
		const rules = await page.request.get(
			coreURL(`/api/documents/${id}/access/rules`),
		)
		expect(await rules.json()).toMatchObject({
			sourceDocumentId: id,
			everyone: "editor",
		})

		await member.context.close()
	})

	const BEARERS: { name: string; headers: Record<string, string> }[] = [
		{ name: "no authorization header", headers: {} },
		{
			name: "a malformed authorization header",
			headers: { authorization: "Bearer" },
		},
		{
			name: "an unissued bearer token",
			headers: { authorization: "Bearer not-a-real-access-token" },
		},
	]

	for (const bearer of BEARERS) {
		test(`refuses an mcp call with ${bearer.name}`, async ({ request }) => {
			const response = await request.post(coreURL("/api/mcp"), {
				headers: {
					...bearer.headers,
					accept: "application/json, text/event-stream",
					"content-type": "application/json",
				},
				data: {
					jsonrpc: "2.0",
					id: 1,
					method: "tools/list",
				},
			})

			expect(response.status()).toBe(401)
		})
	}
})
