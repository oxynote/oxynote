// shared helpers for the api composable test suites in this directory.
// Deliberately not re-exported from app/composables/index.ts: nested
// composables/ files only enter the app's auto-imports through that
// re-export, so nothing here leaks into the app bundle.
import { registerEndpoint } from "@nuxt/test-utils/runtime"
import type { EntryKey } from "@pinia/colada"
import {
	getQuery,
	readBody,
	readFormData,
	setResponseHeader,
	type H3Event,
} from "h3"
import { expect as staticExpect, vi } from "vitest"
import { effectScope, type EffectScope } from "vue"

const scopes: EffectScope[] = []

// the composables' queries inject() their option defaults, which vue only
// allows inside a component or an app context — runWithContext provides
// the latter. Each call runs in its own effect scope, so clearQueryCache
// can stop the queries a test started. The assertion is for eslint's ts
// program, which resolves calls through runWithContext as error typed;
// vue-tsc infers them fine.
export function runInApp<T>(fn: () => T): T {
	const scope = effectScope(true)
	scopes.push(scope)

	return useNuxtApp().runWithContext(() => scope.run(fn)) as T
}

// isXid() only checks for a 20-character length; padding a short prefix
// makes ids that pass the mutations' id guards
export function makeXid(prefix: string): string {
	return prefix.padEnd(20, "0")
}

export interface RecordedCall {
	query: Record<string, unknown>
	body: unknown
}

const disposers: (() => void)[] = []

// registers a request handler on the test-time h3 app that the real api
// clients route through, recording each call for accounting. The returned
// array fills up as requests arrive. The raw event is passed through for
// responders that need to shape the response beyond a body (e.g.
// setResponseStatus).
export function mockEndpoint(
	method: "GET" | "POST" | "PUT" | "DELETE",
	url: string,
	respond: (call: RecordedCall, event: H3Event) => unknown,
): RecordedCall[] {
	const calls: RecordedCall[] = []

	const dispose = registerEndpoint(url, {
		method,
		handler: async (event: H3Event) => {
			const call: RecordedCall = {
				query: getQuery(event),
				body:
					method === "POST" || method === "PUT"
						? await readBody(event)
						: undefined,
			}

			calls.push(call)

			return respond(call, event)
		},
	})

	disposers.push(dispose)

	return calls
}

// packages the deferred-response pattern used to inspect optimistic cache
// state while the request is held in flight
export function mockDeferredEndpoint(
	method: "GET" | "POST" | "PUT" | "DELETE",
	url: string,
) {
	let resolveRequest: (value: unknown) => void = () => undefined
	let rejectRequest: (err: unknown) => void = () => undefined
	let requestReached: () => void = () => undefined
	const reached = new Promise<void>((resolve) => {
		requestReached = resolve
	})

	const calls = mockEndpoint(method, url, () => {
		requestReached()

		return new Promise((resolve, reject) => {
			resolveRequest = resolve
			rejectRequest = reject
		})
	})

	return {
		calls,
		reached,
		resolve: (value: unknown) => {
			resolveRequest(value)
		},
		reject: (err: unknown) => {
			rejectRequest(err)
		},
	}
}

interface RecordedUpload {
	fieldNames: string[]
}

// registers an upload handler on the test-time h3 app that the real api
// clients route through, recording the multipart field names of each call
// for accounting. The test transport hands the fetch body to the handler
// unserialized (node-mock-http assigns it straight to req.body), so the
// field names are read off the original FormData rather than parsed from
// a wire format. The handler answers with the given location header, or
// with no header at all when location is omitted.
export function mockUploadEndpoint(
	url: string,
	location?: string,
): RecordedUpload[] {
	const calls: RecordedUpload[] = []

	const dispose = registerEndpoint(url, {
		method: "PUT",
		handler: async (event: H3Event) => {
			const body = await readFormData(event)

			calls.push({
				fieldNames: [...body.keys()],
			})

			if (location !== undefined) {
				setResponseHeader(event, "location", location)
			}

			return null
		},
	})

	trackEndpointDisposal(dispose)

	return calls
}

// folds a custom registerEndpoint helper's dispose function into
// disposeMockEndpoints' cleanup
export function trackEndpointDisposal(dispose: () => void) {
	disposers.push(dispose)
}

// removes every tracked handler registration — call from an afterEach so
// registrations never leak between tests
export function disposeMockEndpoints() {
	disposers.splice(0).forEach((dispose) => {
		dispose()
	})
}

// queries with equal keys share app-wide cache entries between tests —
// dropping every entry from a beforeEach gives each test a fresh cache.
// The queries of earlier tests are stopped first. A query that still runs
// would put its old entry back.
export function clearQueryCache() {
	scopes.splice(0).forEach((scope) => {
		scope.stop()
	})

	runInApp(() => {
		const queryCache = useQueryCache()

		queryCache.getEntries().forEach((entry) => {
			queryCache.remove(entry)
		})
	})
}

export function seedQueryData(key: EntryKey, data: unknown) {
	runInApp(() => {
		useQueryCache().setQueryData(key, data)
	})
}

export function readQueryData(key: EntryKey): unknown {
	return runInApp(() => useQueryCache().getQueryData(key))
}

// the api composables read the auth session and organization through
// useAuthSession's cache entries; seeding them fresh BEFORE a composable
// is created keeps the eager auth loads from firing and the seeds intact
export function seedAuthSession(userId: string) {
	seedQueryData(["auth", "session"], {
		data: { user: { id: userId } },
		error: null,
	})
}

export function seedAuthOrganization(organizationId: string) {
	seedQueryData(["auth", "organization"], {
		data: { id: organizationId },
		error: null,
	})
}

// asymmetric matchers are typed `any`, which the type-aware lint rejects
// inside object literals; typing them here keeps the assertions unchanged
export const ANY_STRING = staticExpect.any(String) as unknown as string
export const ANY_DATE = staticExpect.any(Date) as unknown as Date

export function matchingString(pattern: RegExp): string {
	return staticExpect.stringMatching(pattern) as string
}

// a stand-in for XMLHttpRequest that a test drives by hand: it records
// what was sent and settles only when told to
export class FakeXMLHttpRequest {
	method = ""
	url = ""
	withCredentials = false
	responseType = ""
	status = 0
	response: unknown = null
	body: FormData | null = null
	abortCalls = 0
	upload = new EventTarget()
	private events = new EventTarget()

	open(method: string, url: string) {
		this.method = method
		this.url = url
	}

	send(body: FormData) {
		this.body = body
	}

	abort() {
		this.abortCalls++
		this.events.dispatchEvent(new Event("abort"))
	}

	addEventListener(type: string, listener: EventListener) {
		this.events.addEventListener(type, listener)
	}

	progress(loaded: number, total: number, lengthComputable = true) {
		this.upload.dispatchEvent(
			Object.assign(new Event("progress"), { loaded, total, lengthComputable }),
		)
	}

	finishUpload() {
		this.upload.dispatchEvent(new Event("load"))
	}

	respond(status: number, response: unknown) {
		this.status = status
		this.response = response
		this.events.dispatchEvent(new Event("load"))
	}

	failToConnect() {
		this.events.dispatchEvent(new Event("error"))
	}
}

// replaces the global XMLHttpRequest with FakeXMLHttpRequest. The array
// fills with each request as it is made.
export function stubXMLHttpRequest(): FakeXMLHttpRequest[] {
	const requests: FakeXMLHttpRequest[] = []

	vi.stubGlobal(
		"XMLHttpRequest",
		class extends FakeXMLHttpRequest {
			constructor() {
				super()
				requests.push(this)
			}
		},
	)

	return requests
}
