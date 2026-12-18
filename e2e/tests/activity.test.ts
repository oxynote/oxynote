import { expect, test } from "@playwright/test"
import {
	activityLog,
	activityTypes,
	draftBranchId,
	historyEntry,
} from "../helpers/activity"
import { createGroup } from "../helpers/access"
import { coreURL, defaultBranchId, documentId, userId } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import {
	addComment,
	commentComposer,
	commentPopover,
} from "../helpers/comments"
import {
	addSubPage,
	contentEditor,
	createDocument,
	documentPersisted,
	pickIcon,
	titleEditor,
	waitForEditor,
} from "../helpers/editor"
import { t } from "../helpers/i18n"
import { authorizeMCPClient, connectMCPClient } from "../helpers/mcp"
import { visit } from "../helpers/page"
import {
	inviteReviewer,
	makeReviewable,
	mergeDraftIntoMain,
	reviewActions,
	switchToBranch,
} from "../helpers/review"
import { signUpWithWorkspace } from "../helpers/workspace"

// a persist lands two seconds after the last change, and an entry only
// exists once its persist is stored.
const PERSISTED = { timeout: 15_000 }

test.describe("activity log", () => {
	// signups, branch operations and the storage debounce add up well past
	// the default budget.
	test.beforeEach(() => {
		test.slow()
	})

	test("credits typed edits to the user and an MCP client's edit to the client", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		const branchId = await defaultBranchId(page, id)
		await contentEditor(page).click()
		await page.keyboard.type("Typed by hand")
		await documentPersisted(page)

		const client = await connectMCPClient(
			await authorizeMCPClient(page, request, "documents:read documents:write"),
		)
		const inserted = await client.callTool({
			name: "insert_blocks",
			arguments: {
				document_id: id,
				branch_id: branchId,
				position: "end",
				content: "<p>Written by an agent</p>",
			},
		})
		await client.close()
		expect(inserted.isError, JSON.stringify(inserted.content)).toBeFalsy()

		await expect
			.poll(async () => {
				const log = await activityLog(page, id, branchId, "?category=content")

				return log.entries.map((e) => e.actor.kind)
			}, PERSISTED)
			.toEqual(["mcp", "user"])

		const [agent, user] = (
			await activityLog(page, id, branchId, "?category=content")
		).entries
		expect(agent?.actor.clientId).toBeTruthy()
		expect(agent?.actor.userId).toBe(user?.actor.userId)
	})

	test("links a content edit to the snapshots around it and records an icon change", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		const branchId = await defaultBranchId(page, id)
		await contentEditor(page).click()
		await page.keyboard.type("Typed by hand")
		await documentPersisted(page)
		await pickIcon(page, "file code")

		await expect
			.poll(() => activityTypes(page, id, branchId), PERSISTED)
			.toEqual([
				"document.icon-changed",
				"content.edited",
				"access.rules-changed",
				"document.created",
			])

		const [icon, edit] = (await activityLog(page, id, branchId)).entries
		expect(icon?.metadata).toEqual({
			from: "mingcute:document-2-fill",
			to: "mingcute:file-code-fill",
		})
		const range = edit?.subject as { before: string; after: string }
		const before = await historyEntry(page, id, branchId, range.before)
		const after = await historyEntry(page, id, branchId, range.after)
		expect(JSON.stringify(before.content)).not.toContain("Typed by hand")
		expect(JSON.stringify(after.content)).toContain("Typed by hand")
	})

	test("records a teammate's comment and its edit, a reply and the resolution, and no content edit for the comment", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		const branchId = await defaultBranchId(page, id)
		await contentEditor(page).click()
		await page.keyboard.type("Worth a look")
		await documentPersisted(page)
		const other = await joinAsSecondUser(browser, page, request)

		await addComment(other.page, "Opening thought")
		await documentPersisted(other.page)

		// the teammate rewords the comment, which stores a second revision.
		// The action menu button carries only an icon.
		await commentPopover(other.page)
			.locator("button:has(.i-lucide\\:ellipsis)")
			.click()
		await other.page
			.getByRole("menuitem", {
				name: t("editor.comment-thread.edit-start-button"),
			})
			.click()
		await commentComposer(other.page).click()
		await other.page.keyboard.press("ControlOrMeta+A")
		await other.page.keyboard.type("Reworded thought")
		await commentPopover(other.page)
			.getByRole("button", {
				name: t("editor.comment-thread.edit-button"),
				exact: true,
			})
			.click()
		await expect
			.poll(() => activityTypes(page, id, branchId, "?category=comment"))
			.toEqual(["comment.edited", "comment.created"])

		await contentEditor(page).locator(".comment-mark").click()
		await commentComposer(page).click()
		await page.keyboard.type("Agreed")
		await commentPopover(page)
			.getByRole("button", {
				name: t("editor.comment-thread.reply-button"),
				exact: true,
			})
			.click()
		await expect(commentPopover(page).getByText("Agreed")).toBeVisible()
		await commentPopover(page)
			.getByRole("button", {
				name: t("editor.comment-thread.resolve-button"),
				exact: true,
			})
			.click()

		await expect
			.poll(() => activityTypes(page, id, branchId, "?category=comment"))
			.toEqual([
				"comment.resolved",
				"comment.replied",
				"comment.edited",
				"comment.created",
			])

		// each entry carries the teammate's text as that write left it
		const comments = await activityLog(page, id, branchId, "?category=comment")
		expect(JSON.stringify(comments.entries[2]?.subject)).toContain(
			"Reworded thought",
		)
		expect(JSON.stringify(comments.entries[3]?.subject)).toContain(
			"Opening thought",
		)
		expect(JSON.stringify(comments.entries[3]?.subject)).not.toContain(
			"Reworded",
		)

		// the comment mark the teammate wrote is the comment's change, so
		// the only edit is the owner's typing
		const edits = await activityLog(page, id, branchId, "?category=content")
		expect(edits.entries).toHaveLength(1)
		expect(edits.entries[0]?.actor.userId).not.toBe(
			comments.entries[2]?.actor.userId,
		)

		await other.context.close()
	})

	test("credits a shared save window only to the people who wrote in it", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		const branchId = await defaultBranchId(page, id)
		await contentEditor(page).click()
		await page.keyboard.type("Worth a look")
		await documentPersisted(page)
		const other = await joinAsSecondUser(browser, page, request)

		// the owner types and renames, and the teammate comments right
		// after, so all of it lands in one save window with the
		// teammate's change the newest.
		await contentEditor(page).click()
		await page.keyboard.type(" today")
		await titleEditor(page).click()
		await page.keyboard.press("ControlOrMeta+A")
		await page.keyboard.type("Shared window")
		await addComment(other.page, "Opening thought")
		await documentPersisted(other.page)

		await expect
			.poll(
				() => activityTypes(page, id, branchId, "?category=document"),
				PERSISTED,
			)
			.toEqual(["document.renamed", "document.created"])

		const [comment] = (
			await activityLog(page, id, branchId, "?category=comment")
		).entries
		const [rename] = (
			await activityLog(page, id, branchId, "?category=document")
		).entries
		const edits = await activityLog(page, id, branchId, "?category=content")
		const teammate = comment?.actor.userId

		expect(teammate).toBeTruthy()
		expect(edits.entries).toHaveLength(1)
		expect(edits.entries[0]?.actor.userId).not.toBe(teammate)
		expect(rename?.actor.userId).toBe(edits.entries[0]?.actor.userId)

		await other.context.close()
	})

	test("records a review and its merge on both branches", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		const other = await joinAsSecondUser(browser, page, request)
		// the owner's member list predates the teammate, so a reload picks
		// them up before the reviewer invite looks for them
		await visit(page, page.url())
		await waitForEditor(page)
		await makeReviewable(page)
		const mainId = await defaultBranchId(page, id)
		const draftId = await draftBranchId(page, id)
		await switchToBranch(page, "draft")
		await contentEditor(page).click()
		await page.keyboard.type("Proposed change")
		await documentPersisted(page)
		await inviteReviewer(page, other.credentials.email)

		// the teammate's page predates the draft, so it reloads to pick
		// the new branch up before switching to it
		await visit(other.page, other.page.url())
		await waitForEditor(other.page)
		await switchToBranch(other.page, "draft")
		await reviewActions(other.page)
			.getByRole("button", {
				name: t("editor.name-editor.review-workflow.approve.title"),
				exact: true,
			})
			.click()
		await expect(
			other.page.getByText(
				t("editor.name-editor.review-workflow.approve.success"),
			),
		).toBeVisible()
		await mergeDraftIntoMain(page)

		await expect(activityTypes(page, id, draftId)).resolves.toEqual([
			"branch.merged",
			"review.approved",
			"review.requested",
			"content.edited",
			"branch.forked",
			"access.rules-changed",
		])
		// the merge's write-back is core's own, so main gains no edit
		await expect(activityTypes(page, id, mainId)).resolves.toEqual([
			"branch.merged",
			"branch.protected",
			"branch.forked",
			"access.rules-changed",
			"document.created",
		])

		await other.context.close()
	})

	test("pages through a branch's log with the cursor", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		await makeReviewable(page)
		const branchId = await defaultBranchId(page, id)

		const first = await activityLog(page, id, branchId, "?limit=1")
		const second = await activityLog(
			page,
			id,
			branchId,
			`?limit=1&before=${first.next ?? ""}`,
		)
		const third = await activityLog(
			page,
			id,
			branchId,
			`?limit=1&before=${second.next ?? ""}`,
		)
		const fourth = await activityLog(
			page,
			id,
			branchId,
			`?limit=1&before=${third.next ?? ""}`,
		)

		expect(first.entries.map((e) => e.type)).toEqual(["branch.protected"])
		expect(first.next).toBeTruthy()
		expect(second.entries.map((e) => e.type)).toEqual(["branch.forked"])
		expect(second.next).toBeTruthy()
		expect(third.entries.map((e) => e.type)).toEqual(["access.rules-changed"])
		expect(third.next).toBeTruthy()
		expect(fourth.entries.map((e) => e.type)).toEqual(["document.created"])
		expect(fourth.next).toBeNull()
	})

	test("refuses the log of a branch from another document", async ({
		page,
		request,
	}) => {
		// a new workspace opens on its welcome document, the other one here
		await signUpWithWorkspace(page, request)
		const welcome = documentId(page)
		const welcomeBranch = await defaultBranchId(page, welcome)
		await createDocument(page)
		const created = documentId(page)

		const response = await page.request.get(
			coreURL(`/api/documents/${created}/branches/${welcomeBranch}/activity`),
		)

		expect(response.status()).toBe(404)
	})

	test("records a page's rule changes and its move", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)
		const welcomeId = documentId(page)
		const ownerId = await userId(page)
		const childId = await addSubPage(page, "Welcome to Oxynote!")
		const branchId = await defaultBranchId(page, childId)
		const groupId = await createGroup(page, "Writers")
		const owner = {
			subject: { type: "user", id: ownerId },
			role: "admin",
			maintainer: true,
		}
		const writers = {
			subject: { type: "group", id: groupId },
			role: "editor",
			maintainer: false,
		}

		const saved = await page.request.put(
			coreURL(`/api/documents/${childId}/access/rules`),
			{ data: { everyone: "hidden", grants: [owner, writers] } },
		)
		expect(saved.status()).toBe(204)
		const deleted = await page.request.delete(
			coreURL(`/api/access-groups/${groupId}`),
		)
		expect(deleted.status()).toBe(204)
		const inherited = await page.request.delete(
			coreURL(`/api/documents/${childId}/access/rules`),
		)
		expect(inherited.status()).toBe(204)
		const moved = await page.request.put(coreURL("/api/documents/tree"), {
			data: { id: childId, parentId: null, sortIndex: 1 },
		})
		expect(moved.ok(), await moved.text()).toBe(true)

		const access = await activityLog(
			page,
			childId,
			branchId,
			"?category=access",
		)
		const [move] = (
			await activityLog(page, childId, branchId, "?category=document")
		).entries

		// the group's name outlives the group. The move to the top level
		// keeps the page's access, so it adds no access entry.
		const listed = { ...writers, options: { maintainerIds: [] } }
		const names = { groupNames: { [groupId]: "Writers" } }
		expect(access.entries.map((e) => [e.type, e.metadata])).toEqual([
			[
				"access.rules-inherited",
				{ everyone: { from: "hidden", to: "" }, removed: [owner] },
			],
			["access.rules-changed", { removed: [listed], ...names }],
			[
				"access.rules-changed",
				{
					everyone: { from: "", to: "hidden" },
					added: [owner, listed],
					...names,
				},
			],
		])
		expect(move?.type).toBe("document.moved")
		expect(move?.metadata).toEqual({ from: welcomeId, to: null })
	})
})
