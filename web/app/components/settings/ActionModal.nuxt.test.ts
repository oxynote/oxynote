import { mountSuspended } from "@nuxt/test-utils/runtime"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import ActionModal from "./ActionModal.vue"
import WorkspaceURLChangeAction from "./general/WorkspaceURLChangeAction.vue"
import McpClientRemovalAction from "./mcp/McpClientRemovalAction.vue"
import McpClientUpdateAction from "./mcp/McpClientUpdateAction.vue"
import { makeMCPClient } from "./mcp/test-helpers"
import type { OrganizationMember } from "./members/workspace"
import TeamCreationAction from "./teams/TeamCreationAction.vue"
import TeamDeletionAction from "./teams/TeamDeletionAction.vue"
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
	settings: {},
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

const TEAM: AccessGroup = {
	id: "team1".padEnd(20, "0"),
	organizationId: "org-1",
	name: "Platform",
	image: null,
	userIds: [],
	createdAt: "2026-01-01T00:00:00Z",
	updatedAt: "2026-01-01T00:00:00Z",
}

function mountModal(props: Record<string, unknown>) {
	return mountSuspended(ActionModal, { props: props })
}

function headerLogo() {
	return document.body.querySelector(
		"[data-slot='dialog-header'] .rounded-full",
	)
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

	it.for([
		{
			name: "creation",
			input: { modelValue: "data-source-creation", opts: DataSourceType.Loki },
			expected: "i-custom-icons:loki",
		},
		{
			name: "update",
			input: {
				modelValue: "data-source-update",
				opts: { ...DATA_SOURCE, type: DataSourceType.MySQL },
			},
			expected: "i-devicon:mysql",
		},
	])(
		"shows the type's logo beside the data source $name title",
		async ({ input, expected }, { expect }) => {
			await mountModal(input)

			const logo = headerLogo()

			expect(logo?.getAttribute("aria-hidden")).toBe("true")
			expect(
				logo?.querySelector(".iconify")?.classList.contains(expected),
			).toBe(true)
		},
	)

	it.for(["data-source-removal", "team-creation"])(
		"shows no logo in the %s title",
		async (action, { expect }) => {
			await mountModal({ modelValue: action, opts: DATA_SOURCE })

			expect(headerLogo()).toBeNull()
		},
	)

	it.for([
		"data-source-creation",
		"data-source-update",
		"data-source-removal",
		"mcp-client-update",
		"mcp-client-removal",
	])("renders nothing for %s without a target", async (action, { expect }) => {
		await mountModal({ modelValue: action, opts: null })

		expect(dialogText()).toBe("")
	})

	it.for([
		{ action: "mcp-client-update", component: McpClientUpdateAction },
		{ action: "mcp-client-removal", component: McpClientRemovalAction },
	])(
		"hands the picked client to the $action form",
		async ({ action, component }, { expect }) => {
			seedQueryData(["mcp", "clients"], [])
			seedQueryData(["mcp", "tools"], [])
			const client = makeMCPClient()
			const wrapper = await mountModal({ modelValue: action, opts: client })

			expect(dialogText()).toContain(
				t(`settings.action-modals.${action}.title`),
			)
			expect(wrapper.findComponent(component).props()).toEqual({ client })
		},
	)

	it("opens the team creation form under its title", async ({ expect }) => {
		mockEndpoint("GET", "/api/access-groups", () => [])
		const wrapper = await mountModal({ modelValue: "team-creation" })

		expect
			.soft(dialogText())
			.toContain(t("settings.action-modals.team-creation.title"))
		expect.soft(wrapper.findComponent(TeamCreationAction).exists()).toBe(true)
	})

	it("hands the picked team to the team deletion form", async ({ expect }) => {
		const wrapper = await mountModal({
			modelValue: "team-deletion",
			opts: TEAM,
		})

		expect
			.soft(dialogText())
			.toContain(t("settings.action-modals.team-deletion.title"))
		expect.soft(dialogText()).toContain("Platform")
		expect
			.soft(wrapper.findComponent(TeamDeletionAction).props("team"))
			.toEqual(TEAM)
	})

	it("renders nothing for a team deletion without a team", async ({
		expect,
	}) => {
		await mountModal({ modelValue: "team-deletion", opts: null })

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
