import type { Breadcrumb, ErrorEvent } from "@sentry/nuxt"

// every page whose path names no organization or document. Any other page
// path is reported as the document route, so a page missing here is only
// mislabelled and never leaks a name.
const FIXED_PAGES = new Set([
	"/accept-invite",
	"/auth-error",
	"/desktop-auth",
	"/github",
	"/login",
	"/oauth-consent",
	"/onboarding",
	"/reset-password",
	"/signup",
	"/slack",
	"/verify-email",
])

// API paths carry IDs, never names, so they are kept.
const API_PREFIXES = ["/api/", "/auth-realtime/", "/core/", "/_nuxt/"]

const DOCUMENT_ROUTE = "/[organizationSlug]/[documentSlug]"

// redactUrl keeps only the path of a URL, so the host of the instance is
// dropped. A page path names an organization or a document, so it becomes
// the route it matched.
export function redactUrl(url: string): string {
	const { pathname } = new URL(url, "http://localhost")
	if (
		FIXED_PAGES.has(pathname) ||
		API_PREFIXES.some((prefix) => pathname.startsWith(prefix))
	) {
		return pathname
	}

	return DOCUMENT_ROUTE
}

// redactEvent redacts every URL and path an error event carries. The
// transaction is a path, or a method and a path, depending on the SDK.
export function redactEvent(event: ErrorEvent): ErrorEvent {
	if (event.request?.url) {
		event.request.url = redactUrl(event.request.url)
	}

	if (event.transaction) {
		event.transaction = event.transaction
			.split(" ")
			.map((part) => (part.startsWith("/") ? redactUrl(part) : part))
			.join(" ")
	}

	const nuxt = event.contexts?.nuxt
	if (typeof nuxt?.path === "string") {
		nuxt.path = redactUrl(nuxt.path)
	}

	for (const exception of event.exception?.values ?? []) {
		for (const frame of exception.stacktrace?.frames ?? []) {
			if (frame.filename) {
				frame.filename = redactFileUrl(frame.filename)
			}

			if (frame.abs_path) {
				frame.abs_path = redactFileUrl(frame.abs_path)
			}
		}
	}

	for (const image of event.debug_meta?.images ?? []) {
		if (image.code_file) {
			image.code_file = redactFileUrl(image.code_file)
		}
	}

	return event
}

// redactBreadcrumb drops console and click breadcrumbs and redacts the URLs
// of the rest. Console messages may quote content, and a click records the
// title and label of the element, which may hold a document name.
export function redactBreadcrumb(breadcrumb: Breadcrumb): Breadcrumb | null {
	const data: Record<string, unknown> = breadcrumb.data ?? {}
	switch (breadcrumb.category) {
		case "console":
		case "ui.click":
		case "ui.input":
			return null
		case "navigation":
			return {
				...breadcrumb,
				data: {
					from:
						typeof data.from === "string" ? redactUrl(data.from) : undefined,
					to: typeof data.to === "string" ? redactUrl(data.to) : undefined,
				},
			}
		case "fetch":
		case "http":
		case "xhr":
			return {
				...breadcrumb,
				data: {
					...data,
					url: typeof data.url === "string" ? redactUrl(data.url) : data.url,
				},
			}
		default:
			return breadcrumb
	}
}

// redactFileUrl turns a script URL into app:// and its redacted path. A
// frame of an error without a stack points at the page itself, so its path
// can name an organization or a document. Sentry finds a frame's source map
// through the debug image of the same file name, so frames and debug images
// go through this alike.
function redactFileUrl(url: string): string {
	if (!/^https?:\/\//.test(url)) {
		return url
	}

	return `app://${redactUrl(url)}`
}
