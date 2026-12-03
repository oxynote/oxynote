import { expect, test, type APIResponse, type Page } from "@playwright/test"
import { coreURL } from "../helpers/api"
import {
	contentEditor,
	openDocumentActions,
	sidebarDocument,
	sidebarDocumentRow,
	waitForEditor,
} from "../helpers/editor"
import { t } from "../helpers/i18n"
import { visit } from "../helpers/page"
import { signUpWithWorkspace } from "../helpers/workspace"

// a 1×1 PNG, so the image block can show that its file loads
const PNG = Buffer.from(
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=",
	"base64",
)

// a folder as a user would pick it: a README, a page in a subfolder, and
// an image beside them
const FILES = [
	{
		path: "docs/README.md",
		content:
			"# Runbooks\n\nStart with [the setup](guide/setup.md#install).\n\n![Logo](img/logo.png)",
	},
	{
		path: "docs/guide/setup.md",
		content:
			"# Setup\n\n## Install\n\nRun it.\n\n| a | b |\n|---|---|\n| 1 | 2 |",
	},
	{ path: "docs/img/logo.png", content: PNG },
]

interface ImportResult {
	documentId: string
	pages: number
	losses: { kind: string; count: number }[]
}

interface TreeNode {
	id: string
	children?: TreeNode[]
}

// treeIds returns the ids of nodes and of every page below them.
function treeIds(nodes: TreeNode[]): string[] {
	return nodes.flatMap((n) => [n.id, ...treeIds(n.children ?? [])])
}

// NAME names the page that holds the import
const NAME = "Team docs"

// importFolder posts FILES as the user, each file under its path, the way
// a chosen folder is uploaded.
async function importFolder(page: Page): Promise<APIResponse> {
	const form = new FormData()
	form.append("name", NAME)

	for (const f of FILES) {
		form.append("file", new Blob([f.content]), f.path)
	}

	return page.request.post(coreURL("/api/documents/import"), {
		multipart: form,
	})
}

test.describe("markdown import", () => {
	test("turns a folder into linked pages under one new page", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)

		const response = await importFolder(page)
		expect(response.status()).toBe(201)

		const result = (await response.json()) as ImportResult
		expect(result.pages).toBe(4)
		expect(result.losses).toEqual([
			expect.objectContaining({ kind: "table-as-code", count: 1 }),
		])

		// the tree change reaches the sidebar over the realtime socket, and
		// the pages sit below the one that holds the import
		const holder = sidebarDocumentRow(page, NAME)
		await expect(holder).toHaveAttribute("data-item-children", "2")
		await holder.hover()
		await holder
			.getByRole("button", {
				name: t("sidebar.item-collapse-trigger-button.open-screen-reader-hint"),
			})
			.click()

		const runbooks = sidebarDocument(page, "Runbooks")
		await expect(runbooks).toHaveAttribute("href", /Runbooks-[a-z0-9]{20}$/)

		const href = await runbooks.getAttribute("href")
		await visit(page, new URL(href ?? "", page.url()).href)
		await waitForEditor(page)

		// the image was stored with the page and is served back
		const logo = contentEditor(page).getByRole("img", { name: "Logo" })
		await expect(logo).toBeVisible()
		await expect
			.poll(() => logo.evaluate((img: HTMLImageElement) => img.naturalWidth), {
				message: "the imported image loads",
			})
			.toBe(1)

		// the link between the two files now points at the setup page,
		// at the heading it named
		const link = contentEditor(page).getByRole("link", {
			name: "the setup",
		})
		const target = new URL((await link.getAttribute("href")) ?? "")
		expect(target.pathname).toMatch(/\/setup-[a-z0-9]{20}$/i)

		await visit(page, target.href)
		await waitForEditor(page)

		await expect(
			contentEditor(page).locator(`[id="${target.hash.slice(1)}"]`),
		).toHaveText("Install")
		await expect(contentEditor(page).locator("pre code")).toContainText(
			"| a | b |",
		)
	})

	test("removes every imported page when the page holding them is deleted", async ({
		page,
		request,
	}) => {
		await signUpWithWorkspace(page, request)

		const response = await importFolder(page)
		expect(response.status()).toBe(201)

		const { documentId } = (await response.json()) as ImportResult
		const tree = await page.request.get(coreURL("/api/documents/tree"))
		const ids = treeIds(
			((await tree.json()) as TreeNode[]).filter((d) => d.id === documentId),
		)
		expect(ids).toHaveLength(4)

		await openDocumentActions(page, NAME)
		await page
			.getByRole("menuitem", {
				name: t("sidebar.item-dropdown-menu-buttons.delete-page"),
			})
			.click()
		await page
			.getByRole("dialog")
			.getByRole("button", {
				name: t("editor.document-deletion-modal.confirm-button"),
			})
			.click()

		// the deletion is a request, an invalidation and a tree refetch,
		// so it gets longer than the default to complete
		await expect(
			page.getByText(
				t("editor.document-deletion-modal.deletion-success", {
					name: NAME,
				}),
			),
		).toBeVisible({ timeout: 15_000 })

		for (const id of ids) {
			const access = await page.request.get(
				coreURL(`/api/documents/${id}/access`),
			)
			expect(access.status(), `page ${id} is gone`).toBe(404)
		}
	})
})
