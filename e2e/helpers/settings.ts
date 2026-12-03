import { expect, type Locator, type Page } from "@playwright/test"
import { t } from "./i18n"

// openSettings opens the settings dialog from the workspace menu in the
// sidebar header and returns the dialog. It shows the profile page.
export async function openSettings(
	page: Page,
	workspaceName: string,
): Promise<Locator> {
	await page.getByRole("button", { name: workspaceName }).click()
	await page
		.getByRole("menuitem", { name: t("sidebar.header.settings") })
		.click()

	const dialog = page.getByRole("dialog")
	await expect(
		dialog.getByRole("heading", { name: t("settings.title") }),
	).toBeVisible()

	return dialog
}

// openSettingsPage shows one page of the open settings dialog. The title
// is the one on the page's row in the dialog's sidebar.
export async function openSettingsPage(
	settings: Locator,
	title: string,
): Promise<void> {
	const row = settings
		.getByRole("navigation")
		.getByRole("button", { name: title, exact: true })
	await row.click()

	await expect(row).toHaveAttribute("aria-current", "page")
}

// memberRow finds the row of a member or a pending invitation on the
// members page of the settings dialog.
export function memberRow(settings: Locator, email: string): Locator {
	const page = settings.page()
	const containers = page
		.locator("div")
		.filter({ hasText: email })
		.filter({
			has: page.getByRole("button", {
				name: t("settings.workspace.members-option-button-screen-reader-hint"),
			}),
		})

	// the card and the page around a row hold its email and its options
	// button too. The row is the one container with no other inside it.
	return settings.locator(containers).filter({ hasNot: containers })
}
