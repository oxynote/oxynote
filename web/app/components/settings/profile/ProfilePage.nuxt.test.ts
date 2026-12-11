import { mountSuspended } from "@nuxt/test-utils/runtime"
import { setResponseHeader } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import ProfilePage from "./ProfilePage.vue"
import {
	findButtonByText,
	mockAuthEndpoint,
	mockAuthOrganization,
	seedAuthAccounts,
	seedAuthConfig,
	seedAuthSession,
	settleMutations,
	t,
	WAIT_FOR_OPTIONS,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

function seedSlack(options: {
	connected?: boolean
	linkSettings?: { notifications: boolean } | null
}) {
	seedQueryData(["slack", "connected"], {
		connected: options.connected ?? false,
		configured: true,
	})
	seedQueryData(
		["slack", "user-link-settings"],
		options.linkSettings === undefined ? null : options.linkSettings,
	)
}

function mountSection() {
	return mountSuspended(ProfilePage)
}

function usernameInput(wrapper: Awaited<ReturnType<typeof mountSection>>) {
	return wrapper.get<HTMLInputElement>("input[type='text']")
}

// the field saves on blur, and the chain behind it runs vee-validate's
// async validation, the update request, and two refetches
async function saveUsername(
	wrapper: Awaited<ReturnType<typeof mountSection>>,
	value?: string,
) {
	if (value !== undefined) {
		await usernameInput(wrapper).setValue(value)
	}

	await usernameInput(wrapper).trigger("blur")

	for (let round = 0; round < 6; round++) {
		await settleMutations()
	}
}

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares
describe("<ProfilePage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({
			id: "u1",
			email: "ada@oxynote.test",
			name: "ada",
			image: "https://cdn.test/ada.png",
		})
		seedAuthAccounts(["credential"])
		seedAuthConfig()
		mockAuthOrganization({ id: "org-1", members: [], invitations: [] })
		seedSlack({})
	})

	afterEach(disposeMockEndpoints)

	it("shows the signed-in email address", async ({ expect }) => {
		const wrapper = await mountSection()

		expect(wrapper.text()).toContain("ada@oxynote.test")
	})

	it("starts the username field from the current name", async ({ expect }) => {
		const wrapper = await mountSection()

		expect(usernameInput(wrapper).element.value).toBe("ada")
	})

	it("fills the username field once a late session arrives", async ({
		expect,
	}) => {
		seedAuthSession(null)

		const wrapper = await mountSection()
		expect(usernameInput(wrapper).element.value).toBe("")

		seedAuthSession({
			id: "u1",
			email: "ada@oxynote.test",
			name: "ada",
			image: "https://cdn.test/ada.png",
		})
		await nextTick()

		expect(usernameInput(wrapper).element.value).toBe("ada")
	})

	it("follows a name that changed since the field was filled", async ({
		expect,
	}) => {
		const wrapper = await mountSection()
		expect(usernameInput(wrapper).element.value).toBe("ada")

		seedAuthSession({
			id: "u1",
			email: "ada@oxynote.test",
			name: "ada-renamed",
			image: "https://cdn.test/ada.png",
		})
		await nextTick()

		expect(usernameInput(wrapper).element.value).toBe("ada-renamed")
	})

	it("leaves a half-typed username alone when the session updates", async ({
		expect,
	}) => {
		const wrapper = await mountSection()
		await usernameInput(wrapper).setValue("half-typed")

		seedAuthSession({
			id: "u1",
			email: "ada@oxynote.test",
			name: "ada-renamed",
			image: "https://cdn.test/ada.png",
		})
		await nextTick()

		expect(usernameInput(wrapper).element.value).toBe("half-typed")
	})

	it("asks to change the email when its pencil is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountSection()
		await findButtonByText(
			wrapper,
			t("settings.profile.email-change-button-screen-reader-hint"),
		).trigger("click")

		expect(wrapper.emitted("email-change")).toHaveLength(1)
	})

	it("asks to change the password when its button is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountSection()
		await findButtonByText(
			wrapper,
			t("settings.profile.password-change-button"),
		).trigger("click")

		expect(wrapper.emitted("password-change")).toHaveLength(1)
	})

	it("offers to set a password when the account has none", async ({
		expect,
	}) => {
		seedAuthAccounts(["github"])
		const wrapper = await mountSection()

		expect(wrapper.text()).toContain(t("settings.profile.password-set-button"))
		expect(wrapper.text()).toContain(
			t("settings.profile.password-description.status-not-set"),
		)
	})

	// the identity provider is the only way in, so a password would never
	// be used
	it("leaves the password out when password login is off", async ({
		expect,
	}) => {
		seedAuthAccounts(["oidc"])
		seedAuthConfig({ methods: ["oidc"], oidcDisplayName: "SSO" })
		const wrapper = await mountSection()

		expect
			.soft(wrapper.text())
			.not.toContain(t("settings.profile.password-label"))
		expect
			.soft(wrapper.text())
			.not.toContain(t("settings.profile.password-set-button"))
	})

	it("asks to delete the account when its button is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountSection()
		await findButtonByText(
			wrapper,
			t("settings.profile.account-deletion-button"),
		).trigger("click")

		expect(wrapper.emitted("account-deletion")).toHaveLength(1)
	})

	it("saves a changed username on blur", async ({ expect }) => {
		const calls = mockAuthEndpoint("update-user", () => ({ status: true }))
		const wrapper = await mountSection()
		await saveUsername(wrapper, "ada-lovelace")

		// the save chains vee-validate's validation, the update request and
		// two refetches, none of which the component signals the end of
		await vi.waitFor(() => {
			expect(calls).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(calls[0]?.body).toEqual({ name: "ada-lovelace" })
	})

	it("confirms a saved username", async ({ expect }) => {
		mockAuthEndpoint("update-user", () => ({ status: true }))
		const wrapper = await mountSection()

		await saveUsername(wrapper, "ada-lovelace")

		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("saves nothing when the username is unchanged", async ({ expect }) => {
		const calls = mockAuthEndpoint("update-user", () => ({ status: true }))
		const wrapper = await mountSection()
		await saveUsername(wrapper)

		expect(calls).toHaveLength(0)
	})

	it.for([
		{ name: "accepts a display name with a space", value: "Ada Lovelace" },
		{ name: "accepts a display name with a dot", value: "ada.lovelace" },
	])("$name", async ({ value }, { expect }) => {
		const calls = mockAuthEndpoint("update-user", () => ({ status: true }))
		const wrapper = await mountSection()

		await saveUsername(wrapper, value)

		await vi.waitFor(() => {
			expect(calls).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(calls[0]?.body).toEqual({ name: value })
		// the toast lands after the refetches that follow the update
		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("rejects a username with characters outside the allowed set", async ({
		expect,
	}) => {
		const calls = mockAuthEndpoint("update-user", () => ({ status: true }))
		const wrapper = await mountSection()
		await saveUsername(wrapper, "ada lovelace!")

		expect(calls).toHaveLength(0)
		// vee-validate renders the message on its own scheduler, with no
		// signal the component surfaces
		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("settings.profile.errors.username-regex"),
			)
		}, WAIT_FOR_OPTIONS)
	})

	it("warns when the username cannot be saved", async ({ expect }) => {
		mockAuthEndpoint("update-user", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSection()

		await saveUsername(wrapper, "ada-lovelace")

		// better-auth backs off internally before surfacing a failed
		// request, and exposes no signal for when it is done
		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("uploads a picked avatar and saves the returned url", async ({
		expect,
	}) => {
		mockEndpoint("PUT", "/api/users/image", (_call, event) => {
			// the composable reads the stored url off the location header
			setResponseHeader(event, "location", "https://cdn.test/new.png")

			return null
		})
		const updates = mockAuthEndpoint("update-user", () => ({ status: true }))
		const wrapper = await mountSection()
		await pickAvatar(wrapper)

		// the upload and the profile update are chained requests, each with
		// its own internal scheduling
		await vi.waitFor(() => {
			expect(updates).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(updates[0]?.body).toEqual({ image: "https://cdn.test/new.png" })
		// the confirmation lands after the refetches that follow the update;
		// leaving it in flight would spill into the next test
		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("updates the avatar when the pre-filled name has a space", async ({
		expect,
	}) => {
		seedAuthSession({
			id: "u1",
			email: "ada@oxynote.test",
			name: "Ada Lovelace",
			image: "https://cdn.test/ada.png",
		})
		mockEndpoint("PUT", "/api/users/image", (_call, event) => {
			setResponseHeader(event, "location", "https://cdn.test/new.png")

			return null
		})
		const updates = mockAuthEndpoint("update-user", () => ({ status: true }))
		const wrapper = await mountSection()

		expect(usernameInput(wrapper).element.value).toBe("Ada Lovelace")

		await pickAvatar(wrapper)

		await vi.waitFor(() => {
			expect(updates).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(updates[0]?.body).toEqual({ image: "https://cdn.test/new.png" })
		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
		expect(toastTitle()).toBe(
			t("settings.profile.success-messages.image.title"),
		)
	})

	it("warns when the avatar upload fails", async ({ expect }) => {
		mockEndpoint("PUT", "/api/users/image", () => {
			throw createError({ status: 500 })
		})
		const wrapper = await mountSection()

		await pickAvatar(wrapper)

		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("does nothing when the file dialog is dismissed", async ({ expect }) => {
		const calls = mockEndpoint("PUT", "/api/users/image", () => ({
			url: "https://cdn.test/new.png",
		}))
		const wrapper = await mountSection()

		await wrapper.get("input[type='file']").trigger("change")
		await settleMutations()

		expect(calls).toHaveLength(0)
	})

	describe("slack notifications", { concurrent: false }, () => {
		it("stays hidden while slack is not connected", async ({ expect }) => {
			seedSlack({ connected: false })
			const wrapper = await mountSection()

			expect(wrapper.text()).not.toContain(
				t("settings.profile.slack-notification-label"),
			)
		})

		it("appears once slack is connected", async ({ expect }) => {
			seedSlack({ connected: true, linkSettings: { notifications: true } })
			const wrapper = await mountSection()

			expect(wrapper.text()).toContain(
				t("settings.profile.slack-notification-label"),
			)
		})

		it.for([
			{ name: "on", input: true, expected: "true" },
			{ name: "off", input: false, expected: "false" },
		])(
			"shows the switch $name when the saved preference is $name",
			async ({ input, expected }, { expect }) => {
				seedSlack({ connected: true, linkSettings: { notifications: input } })
				const calls = mockEndpoint("PUT", "/api/slack/users/settings", () => ({
					notifications: input,
				}))

				const wrapper = await mountSection()
				await settleMutations()

				expect
					.soft(wrapper.get("button[role='switch']").attributes("aria-checked"))
					.toBe(expected)
				expect.soft(calls).toHaveLength(0)
			},
		)

		it("explains how to link an unlinked slack account", async ({ expect }) => {
			seedSlack({ connected: true, linkSettings: null })
			const wrapper = await mountSection()

			expect(wrapper.text()).toContain("link your Slack account")
			expect(wrapper.get("button[role='switch']").attributes("disabled")).toBe(
				"",
			)
		})

		it("saves the new notification preference", async ({ expect }) => {
			seedSlack({ connected: true, linkSettings: { notifications: false } })
			const calls = mockEndpoint("PUT", "/api/slack/users/settings", () => ({
				notifications: true,
			}))
			const wrapper = await mountSection()

			await wrapper.get("button[role='switch']").trigger("click")
			await settleMutations()

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ notifications: true })
			expect(toast.custom).toHaveBeenCalledTimes(1)
		})

		it("puts the switch back and warns when saving fails", async ({
			expect,
		}) => {
			seedSlack({ connected: true, linkSettings: { notifications: false } })
			mockEndpoint("PUT", "/api/slack/users/settings", () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountSection()

			await wrapper.get("button[role='switch']").trigger("click")
			await settleMutations()

			expect(toast.custom).toHaveBeenCalledTimes(1)
			expect(
				wrapper.get("button[role='switch']").attributes("aria-checked"),
			).toBe("false")
		})
	})
})

// showToastMessage hands vue-sonner a render function, so the toast's
// props only exist once that is called
function toastTitle() {
	const render = vi.mocked(toast.custom).mock.calls[0]?.[0]
	if (typeof render !== "function") {
		throw new Error("toast.custom was not called with a render function")
	}

	return (render as () => { props: { title?: string } })().props.title
}

// happy-dom does not let a test click through a real file dialog, so the
// picked file is put on the input directly before its change handler runs
async function pickAvatar(wrapper: Awaited<ReturnType<typeof mountSection>>) {
	const input = wrapper.get("input[type='file']")
	const file = new File(["avatar"], "avatar.png", { type: "image/png" })
	Object.defineProperty(input.element, "files", { value: [file] })

	await input.trigger("change")
	await settleMutations()
}
