import type { VueWrapper } from "@vue/test-utils"

export const MCP_TOOLS: MCPTool[] = [
	{ name: "list_documents", category: "documents", write: false },
	{ name: "create_document", category: "documents", write: true },
	{ name: "list_tags", category: "tags", write: false },
	{ name: "create_tag", category: "tags", write: true },
	{ name: "delete_tag", category: "tags", write: true },
	{ name: "query_data_source", category: "dataSources", write: false },
]

export function makeMCPClient(overrides: Partial<MCPClient> = {}): MCPClient {
	return {
		id: "client1",
		consentId: "consent1",
		name: null,
		registeredName: "Claude Code",
		permissions: MCP_PRESETS.write,
		authorizedAt: "2026-01-02T00:00:00Z",
		lastUsedAt: null,
		...overrides,
	}
}

// each dropdown is named by its row's label. The first one sets every
// category, and the others follow in the order of the categories.
export function accessDropdowns(wrapper: VueWrapper) {
	return wrapper.findAll("[role='combobox']")
}

// opens the dropdown at the index and returns its options, which are
// teleported into <body>.
export async function openAccessDropdown(wrapper: VueWrapper, index: number) {
	await accessDropdowns(wrapper)[index]?.trigger("keydown", { key: "Enter" })
	await nextTick()

	return Array.from(
		document.body.querySelectorAll<HTMLElement>("[role='option']"),
	)
}

export async function pickAccess(
	wrapper: VueWrapper,
	index: number,
	label: string,
) {
	const options = await openAccessDropdown(wrapper, index)
	const option = options.find(
		(o) =>
			o.querySelector(".text-popover-foreground")?.textContent.trim() === label,
	)
	if (!option) {
		throw new Error(`no access option "${label}"`)
	}

	option.dispatchEvent(
		new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
	)
	await nextTick()
}
