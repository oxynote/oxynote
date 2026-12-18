import { setResponseHeader } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
} from "~/composables/api/test-helpers"
import GeneralPage from "./GeneralPage.vue"
import {
	findButtonByText,
	mockAuthEndpoint,
	mockAuthOrganization,
	mockResourceManagers,
	mountUnderTooltipProvider,
	raisedToasts,
	refuseForRole,
	seedAuthOrganization,
	seedAuthSession,
	settleMutations,
	stubViewportMatches,
	t,
	WAIT_FOR_OPTIONS,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares
describe("<GeneralPage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({ id: "u1", email: "ada@oxynote.test", name: "ada" })
	})

	afterEach(disposeMockEndpoints)

	it("renders the page title and description", async ({ expect }) => {
		seedWorkspace()
		const { wrapper } = await mountPage()

		expect(wrapper.get("h2").text()).toBe(t("settings.workspace.general-title"))
		expect(wrapper.text()).toContain(
			t("settings.workspace.general-description"),
		)
	})

	it("lists the variable, data source and tag editors in that order under the workspace card", async ({
		expect,
	}) => {
		seedWorkspace()
		const resourceReads = mockResourceManagers()
		const groupReads = mockEndpoint("GET", "/api/access-groups", () => [])
		const { wrapper } = await mountPage()
		await settleMutations()

		expect(wrapper.findAll("h3").map((label) => label.text())).toEqual([
			`${t("settings.workspace.editors.variables.title")} 0`,
			`${t("settings.workspace.editors.data-sources.title")} 0`,
			`${t("settings.workspace.editors.tags.title")} 0`,
		])
		expect.soft(resourceReads).toHaveLength(1)
		expect.soft(groupReads).toHaveLength(1)
	})

	it("shows the recommended logo size", async ({ expect }) => {
		seedWorkspace()
		const { wrapper } = await mountPage()

		expect(wrapper.text()).toContain(t("settings.workspace.logo-description"))
	})

	it("asks to go back when a narrow screen's back button is pressed", async ({
		expect,
	}) => {
		stubViewportMatches(false)
		seedWorkspace()
		const { wrapper, page } = await mountPage()
		await findButtonByText(
			wrapper,
			t("settings.back-button-screen-reader-hint"),
		).trigger("click")

		expect(page.emitted("back")).toHaveLength(1)
	})

	it("starts the name field from the workspace name", async ({ expect }) => {
		seedWorkspace()
		const { wrapper } = await mountPage()

		expect(nameInput(wrapper).element.value).toBe("Acme")
	})

	it("fills the name field once a late organization arrives", async ({
		expect,
	}) => {
		seedAuthOrganization(null)

		const { wrapper } = await mountPage()
		expect(nameInput(wrapper).element.value).toBe("")

		mockAuthOrganization({
			id: "org-1",
			name: "Acme",
			slug: "acme-corp",
			logo: "",
			members: [member("u1", "ada", "owner")],
			invitations: [],
		})
		await nextTick()

		expect(nameInput(wrapper).element.value).toBe("Acme")
	})

	it("follows a name that changed since the field was filled", async ({
		expect,
	}) => {
		seedWorkspace()

		const { wrapper } = await mountPage()
		expect(nameInput(wrapper).element.value).toBe("Acme")

		mockAuthOrganization({
			id: "org-1",
			name: "Acme-Renamed",
			slug: "acme-corp",
			logo: "",
			members: [member("u1", "ada", "owner")],
			invitations: [],
		})
		await nextTick()

		expect(nameInput(wrapper).element.value).toBe("Acme-Renamed")
	})

	it("leaves a half-typed name alone when the organization updates", async ({
		expect,
	}) => {
		seedWorkspace()

		const { wrapper } = await mountPage()
		await nameInput(wrapper).setValue("half-typed")

		mockAuthOrganization({
			id: "org-1",
			name: "Acme-Renamed",
			slug: "acme-corp",
			logo: "",
			members: [member("u1", "ada", "owner")],
			invitations: [],
		})
		await nextTick()

		expect(nameInput(wrapper).element.value).toBe("half-typed")
	})

	it("shows the workspace url", async ({ expect }) => {
		seedWorkspace()
		const { wrapper } = await mountPage()

		expect(wrapper.text()).toContain(t("settings.workspace.url-prefix"))
		expect(wrapper.text()).toContain("acme-corp")
	})

	it("asks to change the url when its pencil is pressed", async ({
		expect,
	}) => {
		seedWorkspace()
		const { wrapper, page } = await mountPage()
		await findButtonByText(
			wrapper,
			t("settings.workspace.url-change-button-screen-reader-hint"),
		).trigger("click")

		expect(page.emitted("url-change")).toHaveLength(1)
	})

	it("saves a changed workspace name on blur", async ({ expect }) => {
		seedWorkspace()
		const calls = mockAuthEndpoint("organization/update", () => ({
			id: "org-1",
		}))
		const { wrapper } = await mountPage()

		await nameInput(wrapper).setValue("Acme's-EU")
		await nameInput(wrapper).trigger("blur")

		// the save chains vee-validate's validation, the update request and
		// a refetch, none of which the component signals the end of
		await vi.waitFor(() => {
			expect(calls).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(calls[0]?.body).toEqual({
			data: { name: "Acme's-EU" },
			organizationId: "org-1",
		})
	})

	it("retains the saved name when blurred after form submission", async ({
		expect,
	}) => {
		const org = {
			id: "org-1",
			name: "Acme",
			slug: "acme-corp",
			logo: "",
			members: [member("u1", "ada", "owner")],
			invitations: [],
		}
		mockAuthOrganization(org)
		const calls = mockAuthEndpoint("organization/update", (args) => {
			const body = args.body as { data: { name?: string } }
			if (body.data.name) {
				org.name = body.data.name
			}
			return { id: "org-1" }
		})
		const { wrapper } = await mountPage()

		await nameInput(wrapper).setValue("Acme-EU")
		await wrapper.find("form").trigger("submit")
		await settleMutations()

		await vi.waitFor(() => {
			expect(calls).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(calls[0]?.body).toEqual({
			data: { name: "Acme-EU" },
			organizationId: "org-1",
		})

		await nameInput(wrapper).trigger("blur")
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(nameInput(wrapper).element.value).toBe("Acme-EU")
	})

	it("preserves edits made while a save is pending", async ({ expect }) => {
		const org = {
			id: "org-1",
			name: "Acme",
			slug: "acme-corp",
			logo: "",
			members: [member("u1", "ada", "owner")],
			invitations: [],
		}
		mockAuthOrganization(org)
		let resolveUpdate: (value: { id: string }) => void = () => undefined
		let requestDispatched: () => void = () => undefined
		const dispatched = new Promise<void>((resolve) => {
			requestDispatched = resolve
		})
		const calls = mockAuthEndpoint("organization/update", (args) => {
			requestDispatched()
			const body = args.body as { data: { name?: string } }
			if (body.data.name) {
				org.name = body.data.name
			}
			return new Promise<{ id: string }>((resolve) => {
				resolveUpdate = resolve
			})
		})
		const { wrapper } = await mountPage()

		await nameInput(wrapper).setValue("Acme-EU")
		await wrapper.find("form").trigger("submit")
		await dispatched
		await nameInput(wrapper).setValue("Acme-US")

		resolveUpdate({ id: "org-1" })
		await settleMutations()

		expect(calls).toHaveLength(1)
		expect(calls[0]?.body).toEqual({
			data: { name: "Acme-EU" },
			organizationId: "org-1",
		})
		expect(nameInput(wrapper).element.value).toBe("Acme-US")
	})

	it("saves a name made of several words", async ({ expect }) => {
		seedWorkspace()
		const calls = mockAuthEndpoint("organization/update", () => ({
			id: "org-1",
		}))
		const { wrapper } = await mountPage()

		await nameInput(wrapper).setValue("Sea of Clouds")
		await nameInput(wrapper).trigger("blur")

		// the save chains vee-validate's validation, the update request and
		// a refetch, none of which the component signals the end of
		await vi.waitFor(() => {
			expect(calls).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(calls[0]?.body).toEqual({
			data: { name: "Sea of Clouds" },
			organizationId: "org-1",
		})
	})

	it("saves nothing when the name is unchanged", async ({ expect }) => {
		seedWorkspace()
		const calls = mockAuthEndpoint("organization/update", () => ({
			id: "org-1",
		}))
		const { wrapper } = await mountPage()

		await nameInput(wrapper).trigger("blur")
		await settleMutations()

		expect(calls).toHaveLength(0)
	})

	it.for([
		{
			name: "rejects a name with characters outside the allowed set",
			input: "Acme Corp!",
			expected: "settings.workspace.errors.name-regex",
		},
		{
			name: "rejects an apostrophe-only name",
			input: "''",
			expected: "settings.workspace.errors.name-empty-slug",
		},
	])("$name", async ({ input, expected }, { expect }) => {
		seedWorkspace()
		const calls = mockAuthEndpoint("organization/update", () => ({
			id: "org-1",
		}))
		const { wrapper } = await mountPage()

		await nameInput(wrapper).setValue(input)
		await nameInput(wrapper).trigger("blur")

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(t(expected))
		}, WAIT_FOR_OPTIONS)
		expect(calls).toHaveLength(0)
	})

	it("warns when the name cannot be saved", async ({ expect }) => {
		seedWorkspace()
		mockAuthEndpoint("organization/update", () => {
			throw createError({ status: 500 })
		})
		const { wrapper } = await mountPage()

		await nameInput(wrapper).setValue("Acme-EU")
		await nameInput(wrapper).trigger("blur")

		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("uploads a picked logo and saves the returned url", async ({ expect }) => {
		seedWorkspace()
		mockEndpoint("PUT", "/api/organizations/logo", (_call, event) => {
			// the composable reads the stored url off the location header
			setResponseHeader(event, "location", "https://cdn.test/logo.png")

			return null
		})
		const updates = mockAuthEndpoint("organization/update", () => ({
			id: "org-1",
		}))
		const { wrapper } = await mountPage()
		await pickLogo(wrapper)

		await vi.waitFor(() => {
			expect(updates).toHaveLength(1)
		}, WAIT_FOR_OPTIONS)
		expect(updates[0]?.body).toEqual({
			data: { logo: "https://cdn.test/logo.png" },
			organizationId: "org-1",
		})
		// the confirmation lands after the refetch that follows the update;
		// leaving it in flight would spill into the next test
		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("warns when the logo upload fails", async ({ expect }) => {
		seedWorkspace()
		mockEndpoint("PUT", "/api/organizations/logo", () => {
			throw createError({ status: 500 })
		})
		const { wrapper } = await mountPage()

		await pickLogo(wrapper)

		await vi.waitFor(() => {
			expect(toast.custom).toHaveBeenCalledTimes(1)
		}, WAIT_FOR_OPTIONS)
	})

	it("shows only the access denied toast for a refused logo upload", async ({
		expect,
	}) => {
		seedWorkspace()
		mockEndpoint("PUT", "/api/organizations/logo", (_call, event) =>
			refuseForRole(event),
		)
		const { wrapper } = await mountPage()
		await pickLogo(wrapper)
		await settleMutations()

		expect(raisedToasts()).toMatchObject([
			{ type: "error", title: t("general.errors.role-not-allowed") },
		])
	})

	it("opens the file dialog when an owner presses the logo", async ({
		expect,
	}) => {
		seedWorkspace()
		const { wrapper } = await mountPage()
		const input = wrapper.get<HTMLInputElement>("input[type='file']")
		const click = vi.spyOn(input.element, "click")
		await logoAvatar(wrapper).trigger("click")

		expect(click).toHaveBeenCalledTimes(1)
	})

	it("does nothing when the file dialog is dismissed", async ({ expect }) => {
		seedWorkspace()
		const calls = mockEndpoint("PUT", "/api/organizations/logo", () => null)
		const { wrapper } = await mountPage()

		await wrapper.get("input[type='file']").trigger("change")
		await settleMutations()

		expect(calls).toHaveLength(0)
	})

	describe("for a member who is not an owner", { concurrent: false }, () => {
		it("shows the workspace without the controls that change it", async ({
			expect,
		}) => {
			seedWorkspace([member("u1", "ada"), member("u2", "linus", "owner")])
			const { wrapper } = await mountPage()

			expect.soft(wrapper.find("input[type='text']").exists()).toBe(false)
			expect.soft(wrapper.text()).toContain("Acme")
			expect.soft(wrapper.text()).toContain("acme-corp")
			expect
				.soft(() =>
					findButtonByText(
						wrapper,
						t("settings.workspace.url-change-button-screen-reader-hint"),
					),
				)
				.toThrow()
		})

		it("opens no file dialog when the logo is pressed", async ({ expect }) => {
			seedWorkspace([member("u1", "ada"), member("u2", "linus", "owner")])
			const { wrapper } = await mountPage()
			const input = wrapper.get<HTMLInputElement>("input[type='file']")
			const click = vi.spyOn(input.element, "click")
			await logoAvatar(wrapper).trigger("click")

			expect(click).toHaveBeenCalledTimes(0)
		})
	})
})

function member(id: string, name: string, role = "member") {
	return {
		id: `member-${id}`,
		organizationId: "org-1",
		userId: id,
		role: role,
		createdAt: "2026-01-01T00:00:00Z",
		user: { name: name, email: `${name}@oxynote.test`, image: "" },
	}
}

function seedWorkspace(members = [member("u1", "ada", "owner")]) {
	mockAuthOrganization({
		id: "org-1",
		name: "Acme",
		slug: "acme-corp",
		logo: "",
		members: members,
		invitations: [],
	})
}

async function mountPage() {
	const wrapper = await mountUnderTooltipProvider(GeneralPage, {})

	return { wrapper, page: wrapper.findComponent(GeneralPage) }
}

function nameInput(wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"]) {
	return wrapper.get<HTMLInputElement>("input[type='text']")
}

// the logo is the control its label points at
function logoAvatar(wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"]) {
	const text = t("settings.workspace.logo-label")
	const label = wrapper.findAll("label").find((l) => l.text() === text)
	const id = label?.attributes("for") ?? ""

	return wrapper.get(`[id='${id}']`)
}

// happy-dom does not let a test click through a real file dialog, so the
// picked file is put on the input directly before its change handler runs
async function pickLogo(
	wrapper: Awaited<ReturnType<typeof mountPage>>["wrapper"],
) {
	const input = wrapper.get("input[type='file']")
	const file = new File(["logo"], "logo.png", { type: "image/png" })
	Object.defineProperty(input.element, "files", { value: [file] })

	await input.trigger("change")
	await settleMutations()
}
