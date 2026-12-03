export type SettingsPageID =
	"profile" | "general" | "members" | "data-sources" | "mcp" | "apps"

export interface SettingsNavGroup {
	title: string
	pages: {
		id: SettingsPageID
		title: string
		icon: string
		iconClass?: string
	}[]
}
