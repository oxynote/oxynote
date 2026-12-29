import { expect, type Page } from "@playwright/test"
import { coreURL } from "./api"

// ActivityEntry is the part of a log entry the tests assert on.
interface ActivityEntry {
	id: string
	type: string
	actor: {
		kind: string
		userId: string | null
	}
	branch: { id: string; name: string } | null
	data: Record<string, unknown>
}

// HistoryEntry is the part of a history snapshot the tests assert on.
interface HistoryEntry {
	content: unknown
}

// ActivityPage is one page of a document's activity log, newest first.
interface ActivityPage {
	entries: ActivityEntry[]
	next: string | null
}

// activityLog reads a page of a document's activity log as the page's own
// user. The log has no screen yet, so its API is the product's surface.
export async function activityLog(
	page: Page,
	documentId: string,
	query = "",
): Promise<ActivityPage> {
	const response = await page.request.get(
		coreURL(`/api/documents/${documentId}/activity${query}`),
	)
	expect(response.ok(), await response.text()).toBe(true)

	return (await response.json()) as ActivityPage
}

// activityTypes reads the types of a document's newest entries.
export async function activityTypes(
	page: Page,
	documentId: string,
	query = "",
): Promise<string[]> {
	const log = await activityLog(page, documentId, query)

	return log.entries.map((e) => e.type)
}

// walkActivity reads the whole log one entry a page and returns the types in
// order.
export async function walkActivity(
	page: Page,
	documentId: string,
	sort: "newest" | "oldest",
): Promise<string[]> {
	const types: string[] = []
	let cursor = ""

	do {
		const log = await activityLog(
			page,
			documentId,
			`?limit=1&sort=${sort}${cursor}`,
		)
		types.push(...log.entries.map((e) => e.type))
		cursor = log.next ? `&cursor=${log.next}` : ""
	} while (cursor)

	return types
}

// historyEntry reads one snapshot of a branch's history as the page's own
// user.
export async function historyEntry(
	page: Page,
	documentId: string,
	branchId: string,
	id: string,
): Promise<HistoryEntry> {
	const response = await page.request.get(
		coreURL(`/api/documents/${documentId}/branches/${branchId}/history/${id}`),
	)
	expect(response.ok(), await response.text()).toBe(true)

	return (await response.json()) as HistoryEntry
}

// draftBranchId asks core, as the page's own user, for the draft branch
// a reviewable document carries.
export async function draftBranchId(page: Page, id: string): Promise<string> {
	const response = await page.request.get(
		coreURL(`/api/documents/${id}/branches`),
	)
	expect(response.ok()).toBe(true)

	const branches = (await response.json()) as {
		branchId: string
		branchName: string
	}[]
	const branch = branches.find((b) => b.branchName === "draft")

	if (!branch) {
		throw new Error(`document ${id} has no draft branch`)
	}

	return branch.branchId
}
