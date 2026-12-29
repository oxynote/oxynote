import { expect, test } from "@playwright/test"
import {
	activityLog,
	activityTypes,
	draftBranchId,
	historyEntry,
	walkActivity,
} from "../helpers/activity"
import { createGroup, setEveryone } from "../helpers/access"
import { coreURL, defaultBranchId, documentId, userId } from "../helpers/api"
import { joinAsSecondUser } from "../helpers/collaboration"
import {
	addComment,
	commentComposer,
	commentEditField,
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
	disableReview,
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

	test("tells typed edits apart from the ones an agent made for the user", async ({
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
				const log = await activityLog(page, id, "?category=content")

				return log.entries.map((e) => e.actor.kind)
			}, PERSISTED)
			.toEqual(["mcp", "user"])

		const [agent, user] = (await activityLog(page, id, "?category=content"))
			.entries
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
			.poll(() => activityTypes(page, id), PERSISTED)
			.toEqual(["document.icon-changed", "content.edited", "document.created"])

		const [icon, edit] = (await activityLog(page, id)).entries
		expect(icon?.data).toEqual({
			from: "mingcute:document-2-fill",
			to: "mingcute:file-code-fill",
		})
		const { snapshots } = edit?.data as {
			snapshots: { before: string; after: string }
		}
		const before = await historyEntry(page, id, branchId, snapshots.before)
		const after = await historyEntry(page, id, branchId, snapshots.after)
		expect(JSON.stringify(before.content)).not.toContain("Typed by hand")
		expect(JSON.stringify(after.content)).toContain("Typed by hand")
	})

	test("shows a teammate's comment as a live thread, with no entry for its edit", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		await contentEditor(page).click()
		await page.keyboard.type("Worth a look")
		await documentPersisted(page)
		const other = await joinAsSecondUser(browser, page, request)

		await addComment(other.page, "Opening thought")
		await documentPersisted(other.page)

		// the action menu button carries only an icon.
		await commentPopover(other.page)
			.locator("button:has(.i-lucide\\:ellipsis)")
			.click()
		await other.page
			.getByRole("menuitem", {
				name: t("editor.comment-thread.edit-start-button"),
			})
			.click()
		await commentEditField(other.page).click()
		await other.page.keyboard.press("ControlOrMeta+A")
		await other.page.keyboard.type("Reworded thought")
		await commentPopover(other.page)
			.getByRole("button", {
				name: t("editor.comment-thread.edit-button"),
				exact: true,
			})
			.click()
		await expect(
			commentPopover(other.page).getByText("Reworded thought"),
		).toBeVisible()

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
			.poll(() => activityTypes(page, id, "?category=comment"))
			.toEqual(["comment.resolved", "comment.created"])

		// the card holds the thread as it is now, and the text it is on
		const comments = await activityLog(page, id, "?category=comment")
		const card = comments.entries[1]?.data as {
			comment: { id: string; anchor: unknown }
			thread: { resolved: boolean; content: unknown; replies: unknown[] }
		}
		expect(card.comment.anchor).toEqual({
			text: "Worth a look",
			blockType: null,
			section: null,
		})
		expect(card.thread.resolved).toBe(true)
		expect(JSON.stringify(card.thread.content)).toContain("Reworded thought")
		expect(JSON.stringify(card.thread.replies)).toContain("Agreed")

		// the reply has a row only in the log of its thread
		await expect(
			activityTypes(page, id, `?commentId=${card.comment.id}`),
		).resolves.toEqual([
			"comment.resolved",
			"comment.replied",
			"comment.created",
		])
		// the thread belongs to the person who replied in it too
		const owner = comments.entries[0]?.actor.userId ?? ""
		await expect(
			activityTypes(page, id, `?category=comment&userId=${owner}`),
		).resolves.toEqual(["comment.resolved", "comment.created"])
		await expect(
			activityTypes(page, id, "?commentStatus=open&commentStatus=resolved"),
		).resolves.toEqual(["comment.created"])
		await expect(
			activityTypes(page, id, "?commentStatus=resolved"),
		).resolves.toEqual(["comment.created"])
		await expect(
			activityTypes(page, id, "?commentStatus=open"),
		).resolves.toEqual([])

		// the comment mark the teammate wrote is the comment's change, so
		// the only edit is the owner's typing
		const edits = await activityLog(page, id, "?category=content")
		expect(edits.entries).toHaveLength(1)
		expect(edits.entries[0]?.actor.userId).not.toBe(
			comments.entries[1]?.actor.userId,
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
			.poll(() => activityTypes(page, id, "?category=document"), PERSISTED)
			.toEqual(["document.renamed", "document.created"])

		const [comment] = (await activityLog(page, id, "?category=comment")).entries
		const [rename] = (await activityLog(page, id, "?category=document")).entries
		const edits = await activityLog(page, id, "?category=content")
		const teammate = comment?.actor.userId

		expect(teammate).toBeTruthy()
		expect(edits.entries).toHaveLength(1)
		expect(edits.entries[0]?.actor.userId).not.toBe(teammate)
		expect(rename?.actor.userId).toBe(edits.entries[0]?.actor.userId)

		await other.context.close()
	})

	test("records a review and its merge once, and the deleted branch", async ({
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

		// the merge's write-back is core's own, so main gains no edit
		await expect(activityTypes(page, id)).resolves.toEqual([
			"branch.merged",
			"review.approved",
			"review.requested",
			"content.edited",
			"branch.protected",
			"branch.forked",
			"document.created",
		])

		const reviewerId = await userId(other.page)
		const [merge, approval] = (await activityLog(page, id)).entries
		expect(merge?.branch).toEqual({ id: mainId, name: "main" })
		expect(merge?.data).toEqual({
			source: { id: draftId, name: "draft" },
			approvedBy: [reviewerId],
			commentsCleared: 0,
			hooks: { added: 0, updated: 0, removed: 0 },
		})
		expect(approval?.actor.userId).toBe(reviewerId)

		// a merge belongs to both of its branches
		await expect(
			activityTypes(page, id, `?branchId=${mainId}`),
		).resolves.toEqual(["branch.merged", "branch.protected"])
		await expect(
			activityTypes(page, id, `?branchId=${draftId}`),
		).resolves.toEqual([
			"branch.merged",
			"review.approved",
			"review.requested",
			"content.edited",
			"branch.forked",
		])

		// the draft's entries outlive it, under the name it had
		await disableReview(page)
		await expect
			.poll(() => activityTypes(page, id, "?category=branch"))
			.toEqual([
				"branch.unprotected",
				"branch.deleted",
				"branch.merged",
				"branch.protected",
				"branch.forked",
			])
		const drafts = await activityLog(page, id, `?branchId=${draftId}`)
		expect(drafts.entries).toHaveLength(6)
		expect(new Set(drafts.entries.map((e) => e.branch?.name))).toEqual(
			new Set(["draft", "main"]),
		)

		await other.context.close()
	})

	test("pages through the log in both orders with the cursor", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		await makeReviewable(page)

		const newest = ["branch.protected", "branch.forked", "document.created"]

		await expect(walkActivity(page, id, "newest")).resolves.toEqual(newest)
		await expect(walkActivity(page, id, "oldest")).resolves.toEqual(
			newest.toReversed(),
		)
	})

	test("shows the log to a viewer and refuses a member who cannot see the page", async ({
		page,
		request,
		browser,
	}) => {
		await signUpWithWorkspace(page, request)
		await createDocument(page)
		const id = documentId(page)
		const other = await joinAsSecondUser(browser, page, request)

		await setEveryone(page, id, "viewer")
		await expect(activityTypes(other.page, id)).resolves.toEqual([
			"access.rules-changed",
			"document.created",
		])

		await setEveryone(page, id, "hidden")
		const response = await other.page.request.get(
			coreURL(`/api/documents/${id}/activity`),
		)
		expect(response.ok()).toBe(false)

		await other.context.close()
	})

	test("records a page's rule changes and its moves", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)
		const welcomeId = documentId(page)
		const ownerId = await userId(page)
		const childId = await addSubPage(page, "Welcome to Oxynote!")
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

		const access = await activityLog(page, childId, "?category=access")
		const [move] = (await activityLog(page, childId, "?category=document"))
			.entries

		// the group's name outlives the group. The move to the top level
		// keeps the page's access, so it adds no access entry.
		const ownerGrant = {
			...owner,
			subject: { ...owner.subject, name: null },
			maintainerIds: [],
		}
		const writersGrant = {
			...writers,
			subject: { ...writers.subject, name: "Writers" },
			maintainerIds: [],
		}
		expect(access.entries.map((e) => [e.type, e.data])).toEqual([
			[
				"access.rules-inherited",
				{
					everyone: { from: "hidden", to: null },
					added: [],
					removed: [ownerGrant],
					changed: [],
				},
			],
			[
				"access.rules-changed",
				{ everyone: null, added: [], removed: [writersGrant], changed: [] },
			],
			[
				"access.rules-changed",
				{
					everyone: { from: null, to: "hidden" },
					added: [ownerGrant, writersGrant],
					removed: [],
					changed: [],
				},
			],
		])
		expect(move?.type).toBe("document.moved")
		expect(move?.branch).toBeNull()
		expect(move?.data).toEqual({ topLevel: true, parent: null })

		const back = await page.request.put(coreURL("/api/documents/tree"), {
			data: { id: childId, parentId: welcomeId, sortIndex: 0 },
		})
		expect(back.ok(), await back.text()).toBe(true)
		const [returned] = (await activityLog(page, childId, "?category=document"))
			.entries
		expect(returned?.data).toEqual({
			topLevel: false,
			parent: { id: welcomeId, name: "Welcome to Oxynote!" },
		})
	})
})
