import type { Client } from "@modelcontextprotocol/sdk/client/index.js"
import { expect, test } from "@playwright/test"
import { BASE_URL } from "../helpers/config"
import { t } from "../helpers/i18n"
import {
	connectMCPClient,
	grantMCPClient,
	mcpClientOptions,
	openMCPClientAction,
	registerMCPClient,
	setMCPAccess,
} from "../helpers/mcp"
import { visit } from "../helpers/page"
import { openSettings, openSettingsPage } from "../helpers/settings"
import { signUpWithWorkspace } from "../helpers/workspace"

const FULL_SCOPE = "documents:read documents:write data-sources:read"

const toolAccess = { name: t("settings.mcp.permissions.tool-access-label") }
const save = {
	name: t("settings.action-modals.mcp-client-update.submit-button"),
}
const nameField = {
	name: t("settings.action-modals.mcp-client-update.name-label"),
}

async function toolNames(client: Client): Promise<string[]> {
	const { tools } = await client.listTools()

	return tools.map((tool) => tool.name)
}

test.describe("mcp clients", () => {
	test("keeps a client's new name after a reload", async ({
		page,
		request,
	}) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const clientId = await registerMCPClient(request)
		await grantMCPClient(page, request, clientId, FULL_SCOPE)

		await visit(page, home)
		const update = await openMCPClientAction(page, workspace.name, "update")
		await update.getByRole("textbox", nameField).fill("Work laptop")
		await update.getByRole("button", save).click()
		await expect(update).toBeHidden()

		await visit(page, home)
		const settings = await openSettings(page, workspace.name)
		await openSettingsPage(settings, t("settings.mcp.title"))
		await expect(mcpClientOptions(settings, "Work laptop")).toBeVisible()
	})

	test("takes tools away from a connected client when its access is lowered", async ({
		page,
		request,
	}) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const clientId = await registerMCPClient(request)
		const tokens = await grantMCPClient(page, request, clientId, FULL_SCOPE)
		const client = await connectMCPClient(tokens.access_token)
		const createTag = (name: string) =>
			client.callTool({ name: "create_tag", arguments: { name, color: "red" } })

		// the control: the same call works while writing tags is allowed
		expect(await toolNames(client)).toContain("create_tag")
		expect((await createTag("before")).isError).toBeFalsy()

		await visit(page, home)
		const update = await openMCPClientAction(page, workspace.name, "update")
		await update.getByRole("button", toolAccess).click()
		await setMCPAccess(page, "tags", "read")
		await update.getByRole("button", save).click()
		await expect(update).toBeHidden()

		const names = await toolNames(client)
		expect(names).not.toContain("create_tag")
		expect(names).toContain("list_tags")
		expect(names).toContain("create_document")
		await expect(createTag("after")).rejects.toThrow()

		await client.close()
	})

	test("applies the access chosen on the approval page, and a later raise without reconnecting", async ({
		page,
		request,
	}) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const clientId = await registerMCPClient(request)
		const tokens = await grantMCPClient(
			page,
			request,
			clientId,
			FULL_SCOPE,
			BASE_URL,
			async () => {
				await page.getByRole("button", toolAccess).click()
				await setMCPAccess(page, "documents", "read")
				await setMCPAccess(page, "dataSources", "off")
			},
		)
		const client = await connectMCPClient(tokens.access_token)
		const limited = await toolNames(client)
		expect(limited).toContain("list_documents")
		expect(limited).not.toContain("create_document")
		expect(limited).not.toContain("create_tag")
		expect(limited).not.toContain("query_data_source")

		await visit(page, home)
		const update = await openMCPClientAction(page, workspace.name, "update")
		await update.getByRole("button", toolAccess).click()
		await setMCPAccess(page, "documents", "write")
		await update.getByRole("button", save).click()
		await expect(update).toBeHidden()

		const raised = await toolNames(client)
		expect(raised).toContain("create_document")
		expect(raised).not.toContain("create_tag")

		await client.close()
	})

	test("lets the user allow more than the client asked for", async ({
		page,
		request,
	}) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const clientId = await registerMCPClient(request)
		const tokens = await grantMCPClient(
			page,
			request,
			clientId,
			"documents:read",
		)
		const client = await connectMCPClient(tokens.access_token)
		expect(await toolNames(client)).not.toContain("create_document")

		await visit(page, home)
		const update = await openMCPClientAction(page, workspace.name, "update")
		await update.getByRole("button", toolAccess).click()
		await setMCPAccess(page, "documents", "write")
		await update.getByRole("button", save).click()
		await expect(update).toBeHidden()

		expect(await toolNames(client)).toContain("create_document")

		await client.close()
	})

	test("refuses a client once its removal is confirmed", async ({
		page,
		request,
	}) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const clientId = await registerMCPClient(request)
		const tokens = await grantMCPClient(page, request, clientId, FULL_SCOPE)
		const client = await connectMCPClient(tokens.access_token)

		await visit(page, home)
		const removal = await openMCPClientAction(page, workspace.name, "removal")
		await removal
			.getByRole("button", {
				name: t("settings.action-modals.mcp-client-removal.cancel-button"),
			})
			.click()
		await expect(removal).toBeHidden()
		expect(await toolNames(client)).toContain("list_documents")

		await visit(page, home)
		await openMCPClientAction(page, workspace.name, "removal")
		await removal
			.getByRole("button", {
				name: t("settings.action-modals.mcp-client-removal.submit-button"),
			})
			.click()
		await expect(page.getByText(t("settings.mcp.no-clients"))).toBeVisible()
		await expect(client.listTools()).rejects.toThrow()

		await client.close()
	})

	test("shows when a client was last used", async ({ page, request }) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const clientId = await registerMCPClient(request)
		const tokens = await grantMCPClient(page, request, clientId, FULL_SCOPE)
		const never = page.getByText(t("settings.mcp.never-used"), { exact: true })

		await visit(page, home)
		await openSettingsPage(
			await openSettings(page, workspace.name),
			t("settings.mcp.title"),
		)
		await expect(never).toBeVisible()

		const client = await connectMCPClient(tokens.access_token)
		await client.close()

		await visit(page, home)
		const settings = await openSettings(page, workspace.name)
		await openSettingsPage(settings, t("settings.mcp.title"))
		await expect(mcpClientOptions(settings)).toBeVisible()
		await expect(never).toBeHidden()
	})

	test("keeps the name and the limits when a client is approved again", async ({
		page,
		request,
	}) => {
		test.slow()

		const { workspace } = await signUpWithWorkspace(page, request)
		const home = page.url()
		const clientId = await registerMCPClient(request)
		await grantMCPClient(
			page,
			request,
			clientId,
			"documents:read documents:write",
		)

		await visit(page, home)
		const update = await openMCPClientAction(page, workspace.name, "update")
		await update.getByRole("textbox", nameField).fill("Work laptop")
		await update.getByRole("button", toolAccess).click()
		await setMCPAccess(page, "tags", "read")
		await update.getByRole("button", save).click()
		await expect(update).toBeHidden()

		// asking for a new scope brings the approval page back
		const tokens = await grantMCPClient(page, request, clientId, FULL_SCOPE)
		const client = await connectMCPClient(tokens.access_token)
		const names = await toolNames(client)
		expect(names).toContain("create_document")
		expect(names).not.toContain("create_tag")
		expect(names).not.toContain("query_data_source")
		await client.close()

		await visit(page, home)
		const settings = await openSettings(page, workspace.name)
		await openSettingsPage(settings, t("settings.mcp.title"))
		await expect(mcpClientOptions(settings, "Work laptop")).toBeVisible()
	})
})
