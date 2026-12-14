import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
} from "~/composables/api/test-helpers"
import TeamDeletionAction from "./TeamDeletionAction.vue"
import {
	findButtonByText,
	mockResourceManagers,
	mountWithFrozenClock,
	raisedToasts,
	settleActionSubmit,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const TEAM: AccessGroup = {
	id: "team1".padEnd(20, "0"),
	organizationId: "org-1",
	name: "Platform",
	image: null,
	userIds: ["u1"],
	createdAt: "2026-11-14T00:00:00Z",
	updatedAt: "2026-11-14T00:00:00Z",
}
const TEAM_URL = `/api/access-groups/${TEAM.id}`

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares, and the delete flow is driven by the
// global fake timers
describe("<TeamDeletionAction>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		mockResourceManagers()
		mockEndpoint("GET", "/api/access-groups", () => [TEAM])
	})

	afterEach(() => {
		vi.useRealTimers()
		disposeMockEndpoints()
	})

	it("names the team it is about to delete", async ({ expect }) => {
		const wrapper = await mountAction()

		expect(wrapper.get("p").text()).toBe(
			t("settings.action-modals.team-deletion.description", {
				name: TEAM.name,
			}),
		)
		expect(wrapper.get("p span").text()).toBe(TEAM.name)
	})

	it("deletes the team, confirms it and closes", async ({ expect }) => {
		const calls = mockEndpoint("DELETE", TEAM_URL, () => null)
		const wrapper = await mountAction()

		await submit(wrapper)

		expect(calls).toHaveLength(1)
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "success",
				title: t("settings.action-modals.team-deletion.success-message.title", {
					name: TEAM.name,
				}),
			},
		])
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
	})

	it.for([
		{
			name: "explains a failure in general terms",
			code: undefined,
			description:
				"settings.action-modals.team-deletion.error-message.description",
		},
		{
			name: "explains that the team is the last admin of a document",
			code: "access_group.last_admin",
			description:
				"settings.action-modals.team-deletion.last-admin-error-message.description",
		},
		{
			name: "explains that the team is the last maintainer of a document",
			code: "access_group.last_maintainer",
			description:
				"settings.action-modals.team-deletion.last-maintainer-error-message.description",
		},
	])("$name and stays open", async (c, { expect }) => {
		const calls = mockEndpoint("DELETE", TEAM_URL, (_call, event) => {
			setResponseStatus(event, c.code ? 409 : 500)

			return { code: c.code ?? "internal" }
		})
		const wrapper = await mountAction()

		await submit(wrapper)

		expect(calls).toHaveLength(1)
		expect.soft(raisedToasts()).toMatchObject([
			{
				type: "error",
				title: t("settings.action-modals.team-deletion.error-message.title", {
					name: TEAM.name,
				}),
				description: t(c.description, { name: TEAM.name }),
			},
		])
		expect.soft(wrapper.emitted("close")).toBeUndefined()
	})

	it("closes without deleting anything when cancelled", async ({ expect }) => {
		const calls = mockEndpoint("DELETE", TEAM_URL, () => null)
		const wrapper = await mountAction()

		await findButtonByText(
			wrapper,
			t("settings.action-modals.team-deletion.cancel-button"),
		).trigger("click")

		expect(calls).toHaveLength(0)
		expect.soft(raisedToasts()).toEqual([])
		expect.soft(wrapper.emitted("close")).toHaveLength(1)
	})
})

function mountAction() {
	return mountWithFrozenClock(TeamDeletionAction, { props: { team: TEAM } })
}

async function submit(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	await findButtonByText(
		wrapper,
		t("settings.action-modals.team-deletion.submit-button"),
	).trigger("click")
	await settleActionSubmit()
}
