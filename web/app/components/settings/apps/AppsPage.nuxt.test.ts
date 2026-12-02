import { mountSuspended } from "@nuxt/test-utils/runtime"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import AppsPage from "./AppsPage.vue"
import {
	findButtonByText,
	raisedToasts,
	refuseForRole,
	seedAuthOrganization,
	seedAuthSession,
	seedCapabilities,
	settleMutations,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

function seedApps(options: {
	gitHub?: { connected: boolean; configured: boolean }
	slack?: { connected: boolean; configured: boolean }
}) {
	seedQueryData(
		["github", "connected"],
		options.gitHub ?? { connected: false, configured: true },
	)
	seedQueryData(
		["slack", "connected"],
		options.slack ?? { connected: false, configured: true },
	)
}

function mountSection() {
	return mountSuspended(AppsPage)
}

// rows are told apart by the app they name; both offer the same actions
function row(wrapper: Awaited<ReturnType<typeof mountSection>>, app: string) {
	const found = wrapper
		.findAll("div.flex.w-full.items-center")
		.find((el) => el.text().includes(app))
	if (!found) {
		throw new Error(`no app row for "${app}"`)
	}

	return found
}

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares
describe("<AppsPage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		mockEndpoint("GET", "/api/github", () => ({
			connected: false,
			configured: true,
		}))
		mockEndpoint("GET", "/api/slack", () => ({
			connected: false,
			configured: true,
		}))
	})

	afterEach(disposeMockEndpoints)

	it("lists both integrations on a deployment that has them", async ({
		expect,
	}) => {
		seedApps({})

		const wrapper = await mountSection()

		expect(wrapper.text()).toContain(t("settings.apps.github.title"))
		expect(wrapper.text()).toContain(t("settings.apps.slack.title"))
	})

	it("tells an admin what connecting each app enables", async ({ expect }) => {
		seedApps({})

		const wrapper = await mountSection()

		expect
			.soft(row(wrapper, t("settings.apps.github.title")).text())
			.toContain(t("settings.apps.github.description"))
		expect
			.soft(row(wrapper, t("settings.apps.slack.title")).text())
			.toContain(t("settings.apps.slack.description"))
	})

	it("hides github on a deployment without it", async ({ expect }) => {
		seedApps({})
		seedCapabilities({ github: false })

		const wrapper = await mountSection()

		expect(wrapper.text()).not.toContain(t("settings.apps.github.title"))
	})

	it("hides slack on a deployment without it", async ({ expect }) => {
		seedApps({})
		seedCapabilities({ slack: false })

		const wrapper = await mountSection()

		expect(wrapper.text()).not.toContain(t("settings.apps.slack.title"))
	})

	it("offers to connect an unconnected integration", async ({ expect }) => {
		seedApps({})

		const wrapper = await mountSection()

		expect(row(wrapper, t("settings.apps.github.title")).text()).toContain(
			t("settings.apps.github.connect"),
		)
	})

	it("reports a connected integration and offers to disconnect it", async ({
		expect,
	}) => {
		seedApps({ gitHub: { connected: true, configured: true } })

		const wrapper = await mountSection()

		expect(row(wrapper, t("settings.apps.github.title")).text()).toContain(
			t("settings.apps.github.connected"),
		)
		expect(row(wrapper, t("settings.apps.github.title")).text()).toContain(
			t("settings.apps.github.disconnect"),
		)
	})

	it("opens the github install page in the browser", async ({ expect }) => {
		seedApps({})
		mockEndpoint("GET", "/api/github/install", () => ({
			url: "https://github.test/install",
		}))
		const open = vi.fn()
		vi.stubGlobal("open", open)
		const wrapper = await mountSection()

		await row(wrapper, t("settings.apps.github.title"))
			.get("button")
			.trigger("click")
		await settleMutations()

		expect(open).toHaveBeenCalledExactlyOnceWith(
			"https://github.test/install",
			"_blank",
			"noopener",
		)
	})

	it("warns when the github install url cannot be fetched", async ({
		expect,
	}) => {
		seedApps({})
		mockEndpoint("GET", "/api/github/install", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSection()

		await row(wrapper, t("settings.apps.github.title"))
			.get("button")
			.trigger("click")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
	})

	it("opens the slack install page in the browser", async ({ expect }) => {
		seedApps({})
		mockEndpoint("GET", "/api/slack/install", () => ({
			url: "https://slack.test/install",
		}))
		const open = vi.fn()
		vi.stubGlobal("open", open)
		const wrapper = await mountSection()

		await row(wrapper, t("settings.apps.slack.title"))
			.get("button")
			.trigger("click")
		await settleMutations()

		expect(open).toHaveBeenCalledExactlyOnceWith(
			"https://slack.test/install",
			"_blank",
			"noopener",
		)
	})

	it("warns when the slack install url cannot be fetched", async ({
		expect,
	}) => {
		seedApps({})
		mockEndpoint("GET", "/api/slack/install", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSection()

		await row(wrapper, t("settings.apps.slack.title"))
			.get("button")
			.trigger("click")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
	})

	it("disconnects github", async ({ expect }) => {
		seedApps({ gitHub: { connected: true, configured: true } })
		const calls = mockEndpoint("DELETE", "/api/github", () => ({}))
		const wrapper = await mountSection()

		await findButtonByText(
			wrapper,
			t("settings.apps.github.disconnect"),
		).trigger("click")
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(toast.custom).toHaveBeenCalledTimes(0)
	})

	it("warns when github cannot be disconnected", async ({ expect }) => {
		seedApps({ gitHub: { connected: true, configured: true } })
		mockEndpoint("DELETE", "/api/github", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSection()

		await findButtonByText(
			wrapper,
			t("settings.apps.github.disconnect"),
		).trigger("click")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
	})

	it("disconnects slack", async ({ expect }) => {
		seedApps({ slack: { connected: true, configured: true } })
		const calls = mockEndpoint("DELETE", "/api/slack", () => ({}))
		const wrapper = await mountSection()

		await row(wrapper, t("settings.apps.slack.title"))
			.get("button")
			.trigger("click")
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(toast.custom).toHaveBeenCalledTimes(0)
	})

	it("warns when slack cannot be disconnected", async ({ expect }) => {
		seedApps({ slack: { connected: true, configured: true } })
		mockEndpoint("DELETE", "/api/slack", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSection()

		await row(wrapper, t("settings.apps.slack.title"))
			.get("button")
			.trigger("click")
		await settleMutations()

		expect(toast.custom).toHaveBeenCalledTimes(1)
	})

	it.for([
		{ name: "github", endpoint: "/api/github/install" },
		{ name: "slack", endpoint: "/api/slack/install" },
	])(
		"shows only the access denied toast for a refused $name install",
		async ({ name, endpoint }, { expect }) => {
			seedApps({})
			mockEndpoint("GET", endpoint, (_call, event) => refuseForRole(event))
			const wrapper = await mountSection()

			await row(wrapper, t(`settings.apps.${name}.title`))
				.get("button")
				.trigger("click")
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("general.errors.role-not-allowed") },
			])
		},
	)

	it.for([
		{
			name: "github",
			endpoint: "/api/github",
			apps: () => ({ gitHub: { connected: true, configured: true } }),
		},
		{
			name: "slack",
			endpoint: "/api/slack",
			apps: () => ({ slack: { connected: true, configured: true } }),
		},
	])(
		"shows only the access denied toast for a refused $name disconnect",
		async ({ name, endpoint, apps }, { expect }) => {
			seedApps(apps())
			mockEndpoint("DELETE", endpoint, (_call, event) => refuseForRole(event))
			const wrapper = await mountSection()

			await row(wrapper, t(`settings.apps.${name}.title`))
				.get("button")
				.trigger("click")
			await settleMutations()

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("general.errors.role-not-allowed") },
			])
		},
	)

	it("shows a member who is not an admin each status without the controls", async ({
		expect,
	}) => {
		seedAuthSession({ id: "u1" })
		seedAuthOrganization({ members: [{ userId: "u1", role: "editor" }] })
		seedApps({ gitHub: { connected: true, configured: true } })

		const wrapper = await mountSection()

		const gitHub = row(wrapper, t("settings.apps.github.title"))
		const slack = row(wrapper, t("settings.apps.slack.title"))
		expect.soft(gitHub.text()).toContain(t("settings.apps.github.connected"))
		expect.soft(slack.text()).toContain(t("settings.apps.slack.not-connected"))
		expect
			.soft(gitHub.text())
			.toContain(t("settings.apps.github.description-non-admin"))
		expect
			.soft(slack.text())
			.toContain(t("settings.apps.slack.description-non-admin"))
		expect
			.soft(wrapper.text())
			.not.toContain(t("settings.apps.github.description"))
		expect
			.soft(wrapper.text())
			.not.toContain(t("settings.apps.slack.description"))
		expect.soft(wrapper.findAll("button")).toHaveLength(0)
	})

	it("separates the two rows only when both are shown", async ({ expect }) => {
		seedApps({})
		seedCapabilities({ slack: false })

		const wrapper = await mountSection()

		expect(wrapper.find(".my-3\\.5").exists()).toBe(false)
	})
})
