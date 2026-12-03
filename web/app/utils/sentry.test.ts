import { describe, it } from "vitest"
import { redactBreadcrumb, redactEvent, redactUrl } from "./sentry"

const DOCUMENT_ROUTE = "/[organizationSlug]/[documentSlug]"

describe("redactUrl", () => {
	it.for([
		{
			name: "replaces a document path with its route",
			input:
				"https://docs.acme.com/Acme/Q3-Plan-d4fjvq3s2v8g00c0r2pg?branch=b1",
			expected: DOCUMENT_ROUTE,
		},
		{
			name: "replaces an organization path with the document route",
			input: "https://docs.acme.com/Acme",
			expected: DOCUMENT_ROUTE,
		},
		{
			name: "replaces the root path with the document route",
			input: "https://docs.acme.com/",
			expected: DOCUMENT_ROUTE,
		},
		{
			name: "keeps a fixed page without its host or query",
			input: "https://docs.acme.com/reset-password?token=secret",
			expected: "/reset-password",
		},
		{
			name: "keeps an API path without its host or query",
			input:
				"https://docs.acme.com/core/api/documents/d4fjvq3s2v8g00c0r2pg?q=plan",
			expected: "/core/api/documents/d4fjvq3s2v8g00c0r2pg",
		},
		{
			name: "reads a bare path",
			input: "/Acme/Q3-Plan-d4fjvq3s2v8g00c0r2pg",
			expected: DOCUMENT_ROUTE,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(redactUrl(input)).toBe(expected)
	})
})

describe("redactEvent", () => {
	it("redacts the request URL, the transaction and the nuxt path", ({
		expect,
	}) => {
		const event = redactEvent({
			type: undefined,
			request: { url: "https://docs.acme.com/Acme/Q3-Plan" },
			transaction: "GET /Acme/Q3-Plan",
			contexts: { nuxt: { method: "GET", path: "/Acme/Q3-Plan" } },
		})

		expect(event).toEqual({
			type: undefined,
			request: { url: DOCUMENT_ROUTE },
			transaction: `GET ${DOCUMENT_ROUTE}`,
			contexts: { nuxt: { method: "GET", path: DOCUMENT_ROUTE } },
		})
	})

	it("redacts the URLs of stack frames and their debug images", ({
		expect,
	}) => {
		const event = redactEvent({
			type: undefined,
			exception: {
				values: [
					{
						stacktrace: {
							frames: [
								{
									filename: "https://docs.acme.com/_nuxt/entry.js",
									abs_path: "https://docs.acme.com/_nuxt/entry.js",
								},
								{ filename: "https://docs.acme.com/Acme/Q3-Plan" },
								{ filename: "/oxynote/web/server/index.mjs" },
							],
						},
					},
				],
			},
			debug_meta: {
				images: [
					{
						type: "sourcemap",
						code_file: "https://docs.acme.com/_nuxt/entry.js",
						debug_id: "d1",
					},
				],
			},
		})

		expect(event).toEqual({
			type: undefined,
			exception: {
				values: [
					{
						stacktrace: {
							frames: [
								{
									filename: "app:///_nuxt/entry.js",
									abs_path: "app:///_nuxt/entry.js",
								},
								{ filename: `app://${DOCUMENT_ROUTE}` },
								{ filename: "/oxynote/web/server/index.mjs" },
							],
						},
					},
				],
			},
			debug_meta: {
				images: [
					{
						type: "sourcemap",
						code_file: "app:///_nuxt/entry.js",
						debug_id: "d1",
					},
				],
			},
		})
	})

	it("redacts a transaction that is only a path", ({ expect }) => {
		const event = redactEvent({ type: undefined, transaction: "/Acme" })

		expect(event).toEqual({ type: undefined, transaction: DOCUMENT_ROUTE })
	})

	it("leaves an event without URLs as it is", ({ expect }) => {
		const event = redactEvent({ type: undefined, message: "boom" })

		expect(event).toEqual({ type: undefined, message: "boom" })
	})
})

describe("redactBreadcrumb", () => {
	it.for(["console", "ui.click", "ui.input"])(
		"drops a %s breadcrumb",
		(category, { expect }) => {
			expect(redactBreadcrumb({ category, message: "Q3 Plan" })).toBeNull()
		},
	)

	it("redacts both ends of a navigation", ({ expect }) => {
		const breadcrumb = redactBreadcrumb({
			category: "navigation",
			data: { from: "/Acme/Q3-Plan", to: "/login" },
		})

		expect(breadcrumb).toEqual({
			category: "navigation",
			data: { from: DOCUMENT_ROUTE, to: "/login" },
		})
	})

	it("keeps a navigation without a start", ({ expect }) => {
		const breadcrumb = redactBreadcrumb({
			category: "navigation",
			data: { to: "/Acme" },
		})

		expect(breadcrumb).toEqual({
			category: "navigation",
			data: { from: undefined, to: DOCUMENT_ROUTE },
		})
	})

	it("keeps both ends empty for a navigation without data", ({ expect }) => {
		const breadcrumb = redactBreadcrumb({ category: "navigation" })

		expect(breadcrumb).toEqual({
			category: "navigation",
			data: { from: undefined, to: undefined },
		})
	})

	it.for(["fetch", "http", "xhr"])(
		"redacts the URL of a %s breadcrumb and keeps its other data",
		(category, { expect }) => {
			const breadcrumb = redactBreadcrumb({
				category,
				data: {
					method: "GET",
					status_code: 500,
					url: "https://docs.acme.com/core/api/documents?q=plan",
				},
			})

			expect(breadcrumb).toEqual({
				category,
				data: {
					method: "GET",
					status_code: 500,
					url: "/core/api/documents",
				},
			})
		},
	)

	it("keeps a url that is not a string", ({ expect }) => {
		const breadcrumb = redactBreadcrumb({
			category: "xhr",
			data: { url: 42 },
		})

		expect(breadcrumb).toEqual({ category: "xhr", data: { url: 42 } })
	})

	it("leaves a breadcrumb of another category as it is", ({ expect }) => {
		const breadcrumb = { category: "sentry.event", message: "abc" }

		expect(redactBreadcrumb(breadcrumb)).toBe(breadcrumb)
	})
})
