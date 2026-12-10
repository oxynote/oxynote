import { mockNuxtImport } from "@nuxt/test-utils/runtime"
import { flushPromises } from "@vue/test-utils"
import { beforeEach, describe, it, vi } from "vitest"
import {
	clearQueryCache,
	runInApp,
	stubXMLHttpRequest,
	type FakeXMLHttpRequest,
} from "./test-helpers"
import useDocumentImportAPI, {
	DocumentImportError,
	type DocumentImportFile,
} from "./useDocumentImportAPI"
import { DOCUMENT_QUERY_KEYS } from "./useDocumentAPI"
import { AUTH_SESSION_QUERY_KEYS } from "../useAuthSession"

const { navigateToMock } = vi.hoisted(() => ({ navigateToMock: vi.fn() }))

mockNuxtImport("navigateTo", () => navigateToMock)

const RESPONSE = {
	documentId: "d1aaaaaaaaaaaaaaaaaa",
	pages: 2,
	losses: [],
	skipped: [],
}

// the global XMLHttpRequest stub, the navigateTo singleton and the
// app-wide query cache are shared, so the tests cannot interleave
describe("useDocumentImportAPI", { concurrent: false }, () => {
	let requests: FakeXMLHttpRequest[]

	beforeEach(() => {
		clearQueryCache()
		navigateToMock.mockReset()
		requests = stubXMLHttpRequest()
	})

	describe("importDocuments", () => {
		it("posts each file under its path with the session's credentials", async ({
			expect,
		}) => {
			const files = [
				makeFile("docs/README.md", "# Docs"),
				makeFile("docs/img/logo.png", "png"),
			]
			startImport(files)
			await flushPromises()

			const [request] = requests
			const parts = request?.body?.getAll("file") as File[]

			expect(requests).toHaveLength(1)
			expect.soft(request?.method).toBe("POST")
			expect.soft(request?.url).toBe("/api/documents/import")
			expect.soft(request?.withCredentials).toBe(true)
			expect.soft(request?.responseType).toBe("json")
			expect
				.soft(parts.map((part) => part.name))
				.toEqual(["docs/README.md", "docs/img/logo.png"])
		})

		it("reports upload progress as a fraction, and 1 once the upload ends", async ({
			expect,
		}) => {
			const { onUploadProgress } = startImport([makeFile("a.md", "a")])
			await flushPromises()

			requests[0]?.progress(25, 100)
			requests[0]?.progress(5, 0)
			requests[0]?.progress(50, 100, false)
			requests[0]?.finishUpload()

			expect(onUploadProgress.mock.calls).toEqual([[0.25], [1]])
		})

		it("resolves with the response and rereads the document tree on success", async ({
			expect,
		}) => {
			const invalidate = spyOnInvalidate()
			const { result } = startImport([makeFile("a.md", "a")])
			await flushPromises()

			requests[0]?.respond(201, RESPONSE)

			await expect(result).resolves.toEqual(RESPONSE)
			expect.soft(invalidate).toHaveBeenCalledExactlyOnceWith({
				key: DOCUMENT_QUERY_KEYS.root,
			})
			expect.soft(navigateToMock).toHaveBeenCalledTimes(0)
		})

		it("rejects with the status and the server's error code on a refusal", async ({
			expect,
		}) => {
			const invalidate = spyOnInvalidate()
			const { result } = startImport([makeFile("a.png", "a")])
			await flushPromises()

			requests[0]?.respond(400, { code: "import.no_markdown" })

			const err: unknown = await result.catch((e: unknown) => e)

			expect(err).toBeInstanceOf(DocumentImportError)
			expect.soft((err as DocumentImportError).statusCode).toBe(400)
			expect
				.soft((err as DocumentImportError).data)
				.toEqual({ code: "import.no_markdown" })
			expect.soft(invalidate).toHaveBeenCalledTimes(0)
			expect.soft(navigateToMock).toHaveBeenCalledTimes(0)
		})

		it("rereads the member list when the role refuses the import", async ({
			expect,
		}) => {
			const invalidate = spyOnInvalidate()
			const { result } = startImport([makeFile("a.md", "a")])
			await flushPromises()

			requests[0]?.respond(403, { code: "member.forbidden" })

			await expect(result).rejects.toBeInstanceOf(DocumentImportError)
			expect.soft(invalidate).toHaveBeenCalledExactlyOnceWith({
				key: AUTH_SESSION_QUERY_KEYS.organization,
			})
			expect.soft(navigateToMock).toHaveBeenCalledTimes(0)
		})

		it("rejects without data when the refusal has no JSON body", async ({
			expect,
		}) => {
			const { result } = startImport([makeFile("a.md", "a")])
			await flushPromises()

			requests[0]?.respond(502, null)

			const err: unknown = await result.catch((e: unknown) => e)

			expect.soft((err as DocumentImportError).statusCode).toBe(502)
			expect.soft((err as DocumentImportError).data).toBeNull()
		})

		it("sends the user to the login page on a 401", async ({ expect }) => {
			const { result } = startImport([makeFile("a.md", "a")])
			await flushPromises()
			const fullPath = runInApp(() => useRoute().fullPath)

			requests[0]?.respond(401, { code: "auth.unauthorized" })

			await expect(result).rejects.toBeInstanceOf(DocumentImportError)
			expect(navigateToMock).toHaveBeenCalledExactlyOnceWith(
				{
					name: "login",
					query: { next: encodeURIComponent(fullPath || "/") },
				},
				{ replace: false },
			)
		})

		it("rejects with status 0 when the server cannot be reached", async ({
			expect,
		}) => {
			const { result } = startImport([makeFile("a.md", "a")])
			await flushPromises()

			requests[0]?.failToConnect()

			const err: unknown = await result.catch((e: unknown) => e)

			expect.soft(err).toBeInstanceOf(DocumentImportError)
			expect.soft((err as DocumentImportError).statusCode).toBe(0)
		})

		it("sends nothing when the signal fired before the start", async ({
			expect,
		}) => {
			const controller = new AbortController()
			controller.abort()

			const { result } = startImport([makeFile("a.md", "a")], controller)
			const err: unknown = await result.catch((e: unknown) => e)

			expect.soft((err as DOMException).name).toBe("AbortError")
			expect.soft(requests).toHaveLength(0)
		})

		it("aborts the request when the signal fires", async ({ expect }) => {
			const controller = new AbortController()
			const { result } = startImport([makeFile("a.md", "a")], controller)
			await flushPromises()

			controller.abort()

			const err: unknown = await result.catch((e: unknown) => e)

			expect.soft((err as DOMException).name).toBe("AbortError")
			expect.soft(requests[0]?.abortCalls).toBe(1)
		})
	})
})

function makeFile(path: string, content: string): DocumentImportFile {
	return {
		path: path,
		file: new File([content], path.split("/").at(-1) ?? path),
	}
}

function startImport(
	files: DocumentImportFile[],
	controller = new AbortController(),
) {
	const { importDocuments } = runInApp(() => useDocumentImportAPI())
	const onUploadProgress = vi.fn()

	const result = importDocuments.mutateAsync({
		files: files,
		signal: controller.signal,
		onUploadProgress: onUploadProgress,
	})

	return { result, onUploadProgress }
}

function spyOnInvalidate() {
	const queryCache = runInApp(() => useQueryCache())

	return vi.spyOn(queryCache, "invalidateQueries").mockResolvedValue(undefined)
}
