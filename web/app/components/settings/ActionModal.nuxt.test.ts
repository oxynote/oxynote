import { mountSuspended } from "@nuxt/test-utils/runtime"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
} from "~/composables/api/test-helpers"
import ActionModal from "./ActionModal.vue"
import WorkspaceURLChangeAction from "./general/WorkspaceURLChangeAction.vue"
import type { McpRevocationTarget } from "./mcp/mcp"
import type { OrganizationMember } from "./members/workspace"
import {
	clearTeleportedOverlays,
	emitFrom,
	mockAuthOrganization,
	seedAuthAccounts,
	seedAuthConfig,
	seedAuthSession,
	t,
	teleportedButton,
} from "../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const DATA_SOURCE: DataSource = {
	id: "ds1".padEnd(20, "0"),
	name: "Prod metrics",
	type: DataSourceType.Prometheus,
	url: "http://prometheus.test",
	status: DataSourceStatus.Success,
	createdAt: "2026-01-01T00:00:00Z",
	updatedAt: null,
}

const MEMBER: OrganizationMember = {
	id: "member-1",
	organizationId: "org-1",
	userId: "u2",
	role: "member",
	user: { name: "Linus", email: "linus@oxynote.test" },
}

const MCP_CLIENT: McpRevocationTarget = {
	id: "consent-1",
	name: "Claude Code",
}

function mountModal(props: Record<string, unknown>) {
	return mountSuspended(ActionModal, { props: props })
}

function dialogText() {
	return (
		document.body.querySelector("[data-slot='dialog-content']")?.textContent ??
		""
	)
}

// the dialog body is teleported into the shared <body> and the query cache
// is app-wide
describe("<ActionModal>", { concurrent: false }, () => {
	beforeEach(() => {
		clearTeleportedOverlays()
		clearQueryCache()
		seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
		seedAuthAccounts(["credential"])
		seedAuthConfig()
		mockAuthOrganization({
			id: "org-1",
			name: "Acme",
			slug: "acme-corp",
			members: [],
			invitations: [],
		})
		mockEndpoint("GET", "/api/data-sources", () => [])
	})

	afterEach(disposeMockEndpoints)

	it("stays closed while no action is picked", async ({ expect }) => {
		await mountModal({ modelValue: null })

		expect(
			document.body.querySelector("[data-slot='dialog-content']"),
		).toBeNull()
	})

	it.for([
		{
			action: "email-change",
			expectedKey: "settings.action-modals.email-change.title",
		},
		{
			action: "account-deletion",
			expectedKey: "settings.action-modals.account-deletion.title",
		},
		{
			action: "url-change",
			expectedKey: "settings.action-modals.workspace-url-change.title",
		},
		{
			action: "workspace-invitation",
			expectedKey: "settings.action-modals.workspace-invitation.title",
		},
	])(
		"titles the $action modal",
		async ({ action, expectedKey }, { expect }) => {
			await mountModal({ modelValue: action })

			expect(dialogText()).toContain(t(expectedKey))
		},
	)

	it("titles the password modal as a change when a password is set", async ({
		expect,
	}) => {
		await mountModal({ modelValue: "password-change" })

		expect(dialogText()).toContain(
			t("settings.action-modals.password-change.title"),
		)
	})

	it("titles the password modal as a first-time setup when none is set", async ({
		expect,
	}) => {
		seedAuthAccounts(["github"])
		await mountModal({ modelValue: "password-change" })

		expect(dialogText()).toContain(
			t("settings.action-modals.password-change.title-set"),
		)
	})

	it("titles the invitation modal differently once the workspace is full", async ({
		expect,
	}) => {
		mockAuthOrganization({
			id: "org-1",
			members: Array.from({ length: 5 }, (_, i) => ({ id: `m${i}` })),
			invitations: [],
		})
		await mountModal({ modelValue: "workspace-invitation" })

		expect(dialogText()).toContain(
			t(
				"settings.action-modals.workspace-invitation.title-max-members-reached",
			),
		)
	})

	it("keeps the invitation title for any number of members without a limit", async ({
		expect,
	}) => {
		seedAuthConfig({ maxOrganizationMembers: null })
		mockAuthOrganization({
			id: "org-1",
			members: Array.from({ length: 5 }, (_, i) => ({ id: `m${i}` })),
			invitations: [],
		})
		await mountModal({ modelValue: "workspace-invitation" })

		expect(dialogText()).not.toContain(
			t(
				"settings.action-modals.workspace-invitation.title-max-members-reached",
			),
		)
	})

	it("names the member in the removal modal", async ({ expect }) => {
		await mountModal({ modelValue: "workspace-member-removal", opts: MEMBER })

		expect(dialogText()).toContain(
			t("settings.action-modals.workspace-member-removal.title"),
		)
		expect(dialogText()).toContain("Linus")
	})

	it("titles the removal of a pending invitation as a revocation", async ({
		expect,
	}) => {
		await mountModal({
			modelValue: "workspace-member-removal",
			opts: { ...MEMBER, invitationPending: true },
		})

		expect(dialogText()).toContain(
			t("settings.action-modals.workspace-invitation-revocation.title"),
		)
		expect(dialogText()).toContain("linus@oxynote.test")
	})

	it("renders nothing for a member removal without a member", async ({
		expect,
	}) => {
		await mountModal({ modelValue: "workspace-member-removal", opts: null })

		expect(dialogText()).toBe("")
	})

	it("renders nothing for a member removal whose target is not a member", async ({
		expect,
	}) => {
		await mountModal({
			modelValue: "workspace-member-removal",
			opts: DATA_SOURCE,
		})

		expect(dialogText()).toBe("")
	})

	it.for([DataSourceType.PostgreSQL, DataSourceType.Loki])(
		"titles the %s data source creation modal after its type",
		async (type, { expect }) => {
			await mountModal({
				modelValue: "data-source-creation",
				opts: type,
			})

			expect(dialogText()).toContain(
				t(`settings.action-modals.data-source-upsert.title.creation.${type}`),
			)
		},
	)

	it("titles the data source update modal after the target's type", async ({
		expect,
	}) => {
		await mountModal({ modelValue: "data-source-update", opts: DATA_SOURCE })

		expect(dialogText()).toContain(
			t("settings.action-modals.data-source-upsert.title.update.prometheus"),
		)
	})

	it("titles the data source removal modal after the target's type", async ({
		expect,
	}) => {
		await mountModal({ modelValue: "data-source-removal", opts: DATA_SOURCE })

		expect(dialogText()).toContain(
			t("settings.action-modals.data-source-removal.title.prometheus"),
		)
		expect(dialogText()).toContain("Prod metrics")
	})

	it("titles the mcp revocation modal and names the client", async ({
		expect,
	}) => {
		await mountModal({ modelValue: "mcp-revocation", opts: MCP_CLIENT })

		expect(dialogText()).toContain(
			t("settings.action-modals.mcp-revocation.title"),
		)
		expect(dialogText()).toContain("Claude Code")
	})

	it.for([
		"data-source-creation",
		"data-source-update",
		"data-source-removal",
		"mcp-revocation",
	])("renders nothing for %s without a target", async (action, { expect }) => {
		await mountModal({ modelValue: action, opts: null })

		expect(dialogText()).toBe("")
	})

	it("renders nothing for an action it does not know", async ({ expect }) => {
		await mountModal({ modelValue: "teleport-the-workspace" })

		expect(dialogText()).toBe("")
	})

	it("clears the picked action when the close button is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountModal({ modelValue: "email-change" })

		teleportedButton(t("general.modal-close-screen-reader-hint")).click()
		await nextTick()

		expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([null])
	})

	it("clears the picked action when the child action closes", async ({
		expect,
	}) => {
		const wrapper = await mountModal({ modelValue: "email-change" })

		teleportedButton(
			t("settings.action-modals.email-change.cancel-button"),
		).click()
		await nextTick()

		expect(wrapper.emitted("update:modelValue")?.at(-1)).toEqual([null])
	})

	it("passes a slug refresh from the child on to its parent", async ({
		expect,
	}) => {
		const wrapper = await mountModal({ modelValue: "url-change" })

		emitFrom(wrapper, WorkspaceURLChangeAction, "refresh-organization-slug")
		await nextTick()

		expect(wrapper.emitted("refresh-organization-slug")).toHaveLength(1)
	})
})
