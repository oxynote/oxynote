import { mockNuxtImport } from "@nuxt/test-utils/runtime"
import { flushPromises } from "@vue/test-utils"
import { beforeEach, describe, it, vi } from "vitest"
import { t } from "~/components/test-helpers"
import { runInApp } from "~/composables/api/test-helpers"
import plugin, {
	redirectToDocId,
	redirectToFirst,
	redirectToLogin,
	redirectToOrgRoot,
} from "./03.api-fetch"

const {
	navigateToMock,
	useRouteMock,
	fetchMock,
	showToastMessageMock,
	invalidateQueriesMock,
} = vi.hoisted(() => {
	return {
		navigateToMock: vi.fn(),
		useRouteMock: vi.fn(() => ({ fullPath: "/" })),
		fetchMock: { create: vi.fn() },
		showToastMessageMock: vi.fn(),
		invalidateQueriesMock: vi.fn(),
	}
})

vi.mock("~/components/toast", () => ({
	showToastMessage: showToastMessageMock,
}))

mockNuxtImport("navigateTo", () => navigateToMock)
mockNuxtImport("useRoute", () => useRouteMock)
// the auto-imported $fetch binds globalThis.$fetch once, at module eval,
// so stubbing the global from a test body is too late
mockNuxtImport("$fetch", () => fetchMock)
mockNuxtImport("useQueryCache", () => () => ({
	invalidateQueries: invalidateQueriesMock,
}))

// restoreMocks does not touch hand-made vi.fn() singletons in vitest 4 —
// every describe resets the module-level mocks explicitly
function resetSharedMocks() {
	navigateToMock.mockReset()
	useRouteMock.mockReset()
	fetchMock.create.mockReset()
	showToastMessageMock.mockReset()
	invalidateQueriesMock.mockReset()
	invalidateQueriesMock.mockResolvedValue([])
}

const DOC_ID_A = "aaaaaaaaaaaaaaaaaaaa" // xid length
const DOC_ID_B = "bbbbbbbbbbbbbbbbbbbb"

interface CreatedClientOptions {
	baseURL?: string
	credentials?: RequestCredentials
	onRequest?: (ctx: { options: { headers?: unknown } }) => void
	onResponseError?: (ctx: { response: Response }) => Promise<void>
}

// a 403 the way ofetch hands it over, with the parsed body on _data.
function refusal(data: unknown): Response {
	return Object.assign(new Response(null, { status: 403 }), { _data: data })
}

function arrangeFetch() {
	const created: CreatedClientOptions[] = []
	const clients: { id: number }[] = []

	fetchMock.create.mockImplementation((options: CreatedClientOptions) => {
		created.push(options)

		const client = { id: clients.length }
		clients.push(client)

		return client
	})

	return { created, clients }
}

function nuxtAppStub() {
	const runWithContext = vi.fn(async (fn: () => Promise<unknown>) => fn())

	return {
		runWithContext,
		nuxtApp: { runWithContext } as unknown as {
			runWithContext: <T>(fn: () => Promise<T>) => Promise<T>
		},
	}
}

function orgFetcherStub(slug?: string) {
	const refresh = vi
		.fn()
		.mockResolvedValue(
			slug ? { data: { data: { slug } } } : { data: undefined },
		)

	return {
		refresh,
		fetcher: { refresh } as unknown as ReturnType<
			typeof useAuthSession
		>["fetchOrganization"],
	}
}

function docTreeFetcherStub(
	docs?: {
		id: string
		documentName: string
		role?: string
		children?: unknown[]
	}[],
) {
	const refresh = vi.fn().mockResolvedValue({ data: docs })

	return {
		refresh,
		fetcher: { refresh } as unknown as ReturnType<
			typeof useDocumentAPI
		>["fetchDocumentTree"],
	}
}

// the tests assert call accounting on shared module-level mocks
// (mockNuxtImport singletons), so they cannot interleave
describe("03.api-fetch", { concurrent: false }, () => {
	beforeEach(resetSharedMocks)

	it("provides one client per backend api", ({ expect }) => {
		const { created, clients } = arrangeFetch()
		// the plugin type is a union with the void/promise setup variants;
		// this plugin synchronously returns its provide block
		const result = plugin(useNuxtApp()) as unknown as {
			provide: { coreAPIClient: unknown; authRealtimeAPIClient: unknown }
		}

		expect(result.provide.coreAPIClient).toBe(clients[0])
		expect(result.provide.authRealtimeAPIClient).toBe(clients[1])
		// the test runtime config only overrides the auth-realtime base; the
		// core base keeps its empty default
		expect(created[0]?.baseURL).toBe("")
		expect(created[1]?.baseURL).toBe("http://test.local/auth-realtime")
		expect(created[0]?.credentials).toBe("include")
		expect(created[1]?.credentials).toBe("include")
	})

	it.for([
		{ name: "the core api client", index: 0 },
		{ name: "the auth-realtime api client", index: 1 },
	])(
		"$name leaves request headers untouched in the browser",
		({ index }, { expect }) => {
			const { created } = arrangeFetch()
			void plugin(useNuxtApp())

			const options = { headers: { "x-custom": "1" } }
			created[index]?.onRequest?.({ options })

			expect(options.headers).toEqual({ "x-custom": "1" })
		},
	)

	it.for([
		{ name: "the core api client", index: 0 },
		{ name: "the auth-realtime api client", index: 1 },
	])(
		"$name redirects to login on a 401 response",
		async ({ index }, { expect }) => {
			useRouteMock.mockReturnValue({ fullPath: "/docs/current" })
			const { created } = arrangeFetch()
			void plugin(useNuxtApp())

			await created[index]?.onResponseError?.({
				response: new Response(null, { status: 401 }),
			})

			expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
				{
					name: "login",
					query: { next: encodeURIComponent("/docs/current") },
				},
				{ replace: false },
			)
		},
	)

	it("ignores non-401 error responses", async ({ expect }) => {
		const { created } = arrangeFetch()
		void plugin(useNuxtApp())
		await created[0]?.onResponseError?.({
			response: new Response(null, { status: 500 }),
		})

		expect(navigateToMock).toHaveBeenCalledTimes(0)
		expect(showToastMessageMock).toHaveBeenCalledTimes(0)
	})

	it.for([
		{ name: "the core api client", index: 0 },
		{ name: "the auth-realtime api client", index: 1 },
	])(
		"$name shows a role refusal as an error toast",
		async ({ index }, { expect }) => {
			const { created } = arrangeFetch()
			void plugin(useNuxtApp())

			await created[index]?.onResponseError?.({
				response: refusal({ code: "member.forbidden" }),
			})

			expect(showToastMessageMock).toHaveBeenCalledExactlyOnceWith(
				"error",
				t("general.errors.role-not-allowed"),
				t("general.errors.role-not-allowed-description"),
			)
			expect(navigateToMock).toHaveBeenCalledTimes(0)
		},
	)

	it("reads the member list again once per burst of role refusals", async ({
		expect,
	}) => {
		const { created } = arrangeFetch()
		void plugin(useNuxtApp())
		const read = Promise.withResolvers<never[]>()
		invalidateQueriesMock.mockReturnValueOnce(read.promise)
		const refuse = () =>
			created[0]?.onResponseError?.({
				response: refusal({ code: "member.forbidden" }),
			})

		await refuse()
		await refuse()

		expect(invalidateQueriesMock).toHaveBeenCalledExactlyOnceWith({
			key: ["auth", "organization"],
		})

		read.resolve([])
		// the finished read clears its guard in a finally
		await flushPromises()
		await refuse()

		expect(invalidateQueriesMock).toHaveBeenCalledTimes(2)
	})

	it("reads the member list again after a failed read", async ({ expect }) => {
		const { created } = arrangeFetch()
		void plugin(useNuxtApp())
		invalidateQueriesMock.mockRejectedValueOnce(new Error("offline"))
		const refuse = () =>
			created[0]?.onResponseError?.({
				response: refusal({ code: "member.forbidden" }),
			})

		await refuse()
		// the failed read clears its guard in a finally
		await flushPromises()
		await refuse()

		expect(invalidateQueriesMock).toHaveBeenCalledTimes(2)
	})

	it("reads the resource managers again after a resource refusal", async ({
		expect,
	}) => {
		const { created } = arrangeFetch()
		void plugin(useNuxtApp())
		await created[0]?.onResponseError?.({
			response: refusal({ code: "resource_access.forbidden" }),
		})

		expect(invalidateQueriesMock).toHaveBeenCalledExactlyOnceWith({
			key: ["access", "resources"],
		})
		expect(showToastMessageMock).toHaveBeenCalledTimes(0)
	})

	it.for([
		{
			name: "the core api client shows a document role refusal",
			index: 0,
			code: "document_access.insufficient_role",
			description: "general.errors.page-role-not-allowed-description",
		},
		{
			name: "the auth-realtime api client shows a document role refusal",
			index: 1,
			code: "document_access.insufficient_role",
			description: "general.errors.page-role-not-allowed-description",
		},
		{
			name: "the core api client shows a refused delete below a document",
			index: 0,
			code: "document_access.restricted_subtree",
			description: "general.errors.page-subtree-not-allowed-description",
		},
	])(
		"$name and reads the document tree again",
		async ({ index, code, description }, { expect }) => {
			const { created } = arrangeFetch()
			void plugin(useNuxtApp())

			await created[index]?.onResponseError?.({
				response: refusal({ code: code }),
			})

			expect
				.soft(showToastMessageMock)
				.toHaveBeenCalledExactlyOnceWith(
					"error",
					t("general.errors.role-not-allowed"),
					t(description),
				)
			expect.soft(invalidateQueriesMock).toHaveBeenCalledExactlyOnceWith({
				key: ["documents", "tree"],
			})
			expect.soft(navigateToMock).toHaveBeenCalledTimes(0)
		},
	)

	it("reads the document tree again once per burst of document refusals", async ({
		expect,
	}) => {
		const { created } = arrangeFetch()
		void plugin(useNuxtApp())
		const read = Promise.withResolvers<never[]>()
		invalidateQueriesMock.mockReturnValueOnce(read.promise)
		const refuse = () =>
			created[0]?.onResponseError?.({
				response: refusal({ code: "document_access.insufficient_role" }),
			})

		await refuse()
		await refuse()

		expect(invalidateQueriesMock).toHaveBeenCalledTimes(1)

		read.resolve([])
		// the finished read clears its guard in a finally
		await flushPromises()
		await refuse()

		expect.soft(invalidateQueriesMock).toHaveBeenCalledTimes(2)
		expect.soft(showToastMessageMock).toHaveBeenCalledTimes(3)
	})

	it("reads the document tree again after a failed read", async ({
		expect,
	}) => {
		const { created } = arrangeFetch()
		void plugin(useNuxtApp())
		invalidateQueriesMock.mockRejectedValueOnce(new Error("offline"))
		const refuse = () =>
			created[0]?.onResponseError?.({
				response: refusal({ code: "document_access.insufficient_role" }),
			})

		await refuse()
		// the failed read clears its guard in a finally
		await flushPromises()
		await refuse()

		expect(invalidateQueriesMock).toHaveBeenCalledTimes(2)
	})

	// other 403s, like a protected branch, are each caller's to explain.
	it("leaves another 403 to its caller", async ({ expect }) => {
		const { created } = arrangeFetch()
		void plugin(useNuxtApp())
		await created[0]?.onResponseError?.({
			response: refusal({ code: "document.branch_protected" }),
		})

		expect(showToastMessageMock).toHaveBeenCalledTimes(0)
		expect(invalidateQueriesMock).toHaveBeenCalledTimes(0)
	})
})

describe("redirectToLogin", { concurrent: false }, () => {
	beforeEach(resetSharedMocks)

	it("navigates to login with the encoded current path", async ({ expect }) => {
		navigateToMock.mockReturnValue("navigated")
		const { runWithContext, nuxtApp } = nuxtAppStub()
		const result = await redirectToLogin("/docs/a b", true, nuxtApp)

		expect(result).toBe("navigated")
		expect(runWithContext).toHaveBeenCalledTimes(1)
		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			{ name: "login", query: { next: encodeURIComponent("/docs/a b") } },
			{ replace: true },
		)
	})

	it("omits the next param after a sign-out", async ({ expect }) => {
		const signedOut = runInApp(() => useSignedOut())
		signedOut.value = true
		const { nuxtApp } = nuxtAppStub()
		await redirectToLogin("/docs/a b", true, nuxtApp)
		signedOut.value = false

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			{ name: "login", query: { next: undefined } },
			{ replace: true },
		)
	})

	it("omits the next param when there is no current path", async ({
		expect,
	}) => {
		const { nuxtApp } = nuxtAppStub()
		await redirectToLogin(undefined, false, nuxtApp)

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			{ name: "login", query: { next: undefined } },
			{ replace: false },
		)
	})
})

describe("redirectToDocId", { concurrent: false }, () => {
	beforeEach(resetSharedMocks)

	it("navigates to the organization slug and the document id", async ({
		expect,
	}) => {
		navigateToMock.mockReturnValue("navigated")
		const org = orgFetcherStub("My Org")
		const result = await redirectToDocId(DOC_ID_A, org.fetcher)

		expect(result).toBe("navigated")
		expect(org.refresh).toHaveBeenCalledTimes(1)
		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			`/My-Org/${DOC_ID_A}`,
			{ replace: true },
		)
	})

	it("falls back to the root when the organization is missing", async ({
		expect,
	}) => {
		const org = orgFetcherStub()
		await redirectToDocId(DOC_ID_A, org.fetcher)

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith("/", {
			replace: true,
		})
	})
})

describe("redirectToOrgRoot", { concurrent: false }, () => {
	beforeEach(resetSharedMocks)

	it("navigates to the organization root", async ({ expect }) => {
		navigateToMock.mockReturnValue("navigated")
		const org = orgFetcherStub("My Org")
		const result = await redirectToOrgRoot(org.fetcher)

		expect(result).toBe("navigated")
		expect(org.refresh).toHaveBeenCalledTimes(1)
		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith("/My-Org", {
			replace: true,
		})
	})

	it("falls back to the bare root when the organization is missing", async ({
		expect,
	}) => {
		const org = orgFetcherStub()
		await redirectToOrgRoot(org.fetcher)

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith("/", {
			replace: true,
		})
	})
})

describe("redirectToFirst", { concurrent: false }, () => {
	beforeEach(resetSharedMocks)

	it("resolves the organization when no name is given", async ({ expect }) => {
		navigateToMock.mockReturnValue("navigated")
		const org = orgFetcherStub("My Org")
		const tree = docTreeFetcherStub([{ id: DOC_ID_A, documentName: "My Doc" }])
		const result = await redirectToFirst(null, org.fetcher, tree.fetcher, null)

		expect(result).toBe("navigated")
		expect(org.refresh).toHaveBeenCalledTimes(1)
		expect(tree.refresh).toHaveBeenCalledTimes(1)
		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			`/My-Org/My-Doc-${DOC_ID_A}`,
			{ replace: true },
		)
	})

	it("skips the organization fetch when a name is given", async ({
		expect,
	}) => {
		const org = orgFetcherStub("My Org")
		const tree = docTreeFetcherStub([{ id: DOC_ID_A, documentName: "My Doc" }])
		await redirectToFirst("Other Org", org.fetcher, tree.fetcher, null)

		expect(org.refresh).toHaveBeenCalledTimes(0)
		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			`/Other-Org/My-Doc-${DOC_ID_A}`,
			{ replace: true },
		)
	})

	it("falls back to the root without touching the tree when the organization is missing", async ({
		expect,
	}) => {
		const org = orgFetcherStub()
		const tree = docTreeFetcherStub([{ id: DOC_ID_A, documentName: "My Doc" }])
		await redirectToFirst(null, org.fetcher, tree.fetcher, null)

		expect(tree.refresh).toHaveBeenCalledTimes(0)
		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith("/", {
			replace: true,
		})
	})

	it("navigates to the organization root when the tree is empty", async ({
		expect,
	}) => {
		const org = orgFetcherStub("My Org")
		const tree = docTreeFetcherStub([])
		await redirectToFirst(null, org.fetcher, tree.fetcher, null)

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith("/My-Org", {
			replace: true,
		})
	})

	it("skips the document that is pending deletion", async ({ expect }) => {
		const org = orgFetcherStub("My Org")
		const tree = docTreeFetcherStub([
			{ id: DOC_ID_A, documentName: "My Doc" },
			{ id: DOC_ID_B, documentName: "Other Doc" },
		])
		await redirectToFirst(null, org.fetcher, tree.fetcher, DOC_ID_A)

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			`/My-Org/Other-Doc-${DOC_ID_B}`,
			{ replace: true },
		)
	})

	it("opens the closest document below a hidden top-level document", async ({
		expect,
	}) => {
		const org = orgFetcherStub("My Org")
		const tree = docTreeFetcherStub([
			{
				id: DOC_ID_A,
				documentName: "",
				role: "hidden",
				children: [{ id: DOC_ID_B, documentName: "Other Doc" }],
			},
		])
		await redirectToFirst(null, org.fetcher, tree.fetcher, null)

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
			`/My-Org/Other-Doc-${DOC_ID_B}`,
			{ replace: true },
		)
	})

	it("navigates to the organization root when every document is pending deletion", async ({
		expect,
	}) => {
		const org = orgFetcherStub("My Org")
		const tree = docTreeFetcherStub([{ id: DOC_ID_A, documentName: "My Doc" }])
		await redirectToFirst(null, org.fetcher, tree.fetcher, DOC_ID_A)

		expect(navigateToMock).toHaveBeenCalledExactlyOnceWith("/My-Org", {
			replace: true,
		})
	})
})
