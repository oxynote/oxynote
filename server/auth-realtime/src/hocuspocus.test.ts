import {
	afterEach,
	describe,
	it,
	vi,
	type ExpectStatic,
	type Mock,
} from "vitest"
import * as Y from "yjs"
import { AxiosError, type AxiosResponse } from "axios"
import { Connection, Document, OutgoingMessage } from "@hocuspocus/server"
import {
	createDocumentHooks,
	createHocuspocus,
	parseDocumentName,
	closeDocumentConnections,
	closeUserConnections,
	resetConnections,
	resolveBranchId,
	type AuthSession,
} from "./hocuspocus.js"
import { LoggedError } from "./logging.js"
import { replaceYdocContent, transformer } from "./ydocument.js"
import { EDITOR_SCHEMA_VERSION } from "@oxynote/common/schema-version"
import type { BranchSummary } from "./core.js"
import {
	fragmentXml,
	stubCore,
	stubLog,
	type StubCore,
} from "./test-helpers.js"

type ConnectedDocument = Y.Doc & { broadcastStateless: Mock }

const SESSION: AuthSession = {
	user: { id: "user-1" },
	session: {
		activeOrganizationId: "org-1",
		expiresAt: new Date("2100-01-01T00:00:00.000Z"),
	},
}

function sessionExpiringAt(expiresAt: Date): AuthSession {
	return {
		...SESSION,
		session: {
			...SESSION.session,
			expiresAt,
		},
	}
}

function expectUnused(
	expect: ExpectStatic,
	...collaborators: Record<string, Mock>[]
) {
	for (const collaborator of collaborators) {
		for (const fn of Object.values(collaborator)) {
			expect(fn).toHaveBeenCalledTimes(0)
		}
	}
}

function stubAuth(session: AuthSession | null = SESSION) {
	return { getSession: vi.fn().mockResolvedValue(session) }
}

// the hocuspocus Document adds the stateless broadcast the store hook
// reaches for when a persist fails
function connectedDocument(): ConnectedDocument {
	const doc = new Y.Doc() as ConnectedDocument
	doc.broadcastStateless = vi.fn()

	return doc
}

function seededDocument(name = "Runbook"): ConnectedDocument {
	const doc = connectedDocument()
	replaceYdocContent(doc, {
		name,
		content: {
			type: "doc",
			content: [
				{
					type: "paragraph",
					attrs: { uid: "p1" },
					content: [
						{
							type: "text",
							text: "Restart it",
						},
					],
				},
			],
		},
		icon: "lucide:file",
	})

	return doc
}

// the query parameters a client on this server's editor schema connects
// with
function currentClient(): URLSearchParams {
	return new URLSearchParams({
		schemaVersion: String(EDITOR_SCHEMA_VERSION),
	})
}

function hooksWith(core: StubCore, session: AuthSession | null = SESSION) {
	return createDocumentHooks({
		auth: stubAuth(session),
		core,
		log: stubLog(),
	})
}

// coreFailure is the error axios throws when core answers with status.
function coreFailure(status: number): AxiosError {
	return new AxiosError(
		`Request failed with status code ${String(status)}`,
		AxiosError.ERR_BAD_RESPONSE,
		undefined,
		undefined,
		{ status } as AxiosResponse,
	)
}

describe("parseDocumentName", () => {
	it.for([
		{
			name: "a concrete branch id",
			input: "doc1-branch1",
			expected: {
				documentId: "doc1",
				branchIdentifier: "branch1",
			},
		},
		{
			name: "the default branch marker",
			input: "doc1-default",
			expected: {
				documentId: "doc1",
				branchIdentifier: "default",
			},
		},
		{
			name: "a branch identifier containing dashes",
			input: "doc1-feature-x-2",
			expected: {
				documentId: "doc1",
				branchIdentifier: "feature-x-2",
			},
		},
	])(
		"splits $name on the first dash",
		({ input, expected }, { expect }) => {
			expect(parseDocumentName(input)).toEqual(expected)
		},
	)
})

describe("resolveBranchId", () => {
	it("returns a concrete branch identifier without asking core", async ({
		expect,
	}) => {
		const core = stubCore()
		const branchId = await resolveBranchId(core, "doc1", "branch1")

		expect(branchId).toBe("branch1")
		expect(core.fetchBranches).toHaveBeenCalledTimes(0)
	})

	// the main branch is identified by its default flag, not by being
	// first in the list or by its name
	it("resolves 'default' to the branch core flags as default", async ({
		expect,
	}) => {
		const core = stubCore()
		core.fetchBranches.mockResolvedValue([
			{
				branchId: "branch-2",
				default: false,
				protected: false,
			},
			{
				branchId: "branch-1",
				default: true,
				protected: false,
			},
		])
		const branchId = await resolveBranchId(core, "doc1", "default")

		expect(branchId).toBe("branch-1")
		expect(core.fetchBranches).toHaveBeenCalledWith("doc1")
	})

	it("throws when no branch is flagged as default", async ({
		expect,
	}) => {
		const core = stubCore()
		core.fetchBranches.mockResolvedValue([
			{
				branchId: "branch-2",
				default: false,
				protected: false,
			},
		])

		await expect(
			resolveBranchId(core, "doc1", "default"),
		).rejects.toThrow("no default branch found for document doc1")
	})

	it("throws when the document has no branches", async ({ expect }) => {
		const core = stubCore()
		core.fetchBranches.mockResolvedValue([])

		await expect(
			resolveBranchId(core, "doc1", "default"),
		).rejects.toThrow("document doc1 has no branches")
	})

	it("propagates a failed branch lookup", async ({ expect }) => {
		const failure = new Error("core unreachable")
		const core = stubCore()
		core.fetchBranches.mockRejectedValue(failure)

		await expect(
			resolveBranchId(core, "doc1", "default"),
		).rejects.toBe(failure)
	})
})

describe("createDocumentHooks", () => {
	describe("onAuthenticate", () => {
		it("returns the session for an authenticated connection", async ({
			expect,
		}) => {
			const core = stubCore()
			const auth = stubAuth()
			const hooks = createDocumentHooks({
				auth,
				core,
				log: stubLog(),
			})
			const result = await hooks.onAuthenticate({
				connectionConfig: { readOnly: false },
				documentName: "doc1-branch1",
				request: {},
				requestHeaders: { cookie: "auth.session=abc" },
				requestParameters: currentClient(),
				token: "",
			})

			expect(result).toEqual({
				session: SESSION,
				documentId: "doc1",
				documentName: "doc1-branch1",
				sweeps: 0,
			})
			expect(auth.getSession).toHaveBeenCalledTimes(1)
		})

		it.for([
			{ name: "an admin", input: "admin", expected: false },
			{ name: "an editor", input: "editor", expected: false },
			{ name: "a viewer", input: "viewer", expected: true },
			{
				name: "an unknown role",
				input: "owner",
				expected: true,
			},
		] as const)(
			"sets read-only to $expected for $name of the page",
			async ({ input, expected }, { expect }) => {
				const core = stubCore()
				core.fetchDocumentRole.mockResolvedValue(input)
				core.fetchBranches.mockResolvedValue([
					{
						branchId: "branch1",
						default: false,
						protected: false,
					},
				])
				const hooks = hooksWith(core)
				const connectionConfig = { readOnly: false }

				await hooks.onAuthenticate({
					connectionConfig,
					documentName: "doc1-branch1",
					request: {},
					requestHeaders: {
						cookie: "auth.session=abc",
					},
					requestParameters: currentClient(),
					token: "",
				})

				expect(connectionConfig.readOnly).toBe(expected)
				expect.soft(
					core.fetchDocumentRole,
				).toHaveBeenCalledTimes(1)
			},
		)

		// keeping an edit out of the document is the only way to keep it
		// out of the whole-document state a later persist carries
		it("locks the connection to a protected branch", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranches.mockResolvedValue([
				{
					branchId: "branch1",
					default: false,
					protected: true,
				},
			])
			const hooks = hooksWith(core)
			const connectionConfig = { readOnly: false }
			await hooks.onAuthenticate({
				connectionConfig,
				documentName: "doc1-branch1",
				request: {},
				requestHeaders: { cookie: "auth.session=abc" },
				requestParameters: currentClient(),
				token: "",
			})

			expect(connectionConfig.readOnly).toBe(true)
		})

		// the document name may carry "default" rather than a branch id,
		// which is the branch core flags as the document's own
		it("locks the connection when the default branch is protected", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranches.mockResolvedValue([
				{
					branchId: "branch-2",
					default: false,
					protected: false,
				},
				{
					branchId: "branch-1",
					default: true,
					protected: true,
				},
			])
			const hooks = hooksWith(core)
			const connectionConfig = { readOnly: false }
			await hooks.onAuthenticate({
				connectionConfig,
				documentName: "doc1-default",
				request: {},
				requestHeaders: { cookie: "auth.session=abc" },
				requestParameters: currentClient(),
				token: "",
			})

			expect(connectionConfig.readOnly).toBe(true)
		})

		// a deleted branch is not listed, but its document may still be
		// open. A client that reconnects to it must not write, because no
		// store can keep the edit.
		it("locks the connection when core does not list the branch", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranches.mockResolvedValue([
				{
					branchId: "branch2",
					default: true,
					protected: false,
				},
			])
			const hooks = hooksWith(core)
			const connectionConfig = { readOnly: false }
			await hooks.onAuthenticate({
				connectionConfig,
				documentName: "doc1-branch1",
				request: {},
				requestHeaders: { cookie: "auth.session=abc" },
				requestParameters: currentClient(),
				token: "",
			})

			expect(connectionConfig.readOnly).toBe(true)
		})

		it("leaves the connection writable when the branch takes writes", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranches.mockResolvedValue([
				{
					branchId: "branch1",
					default: false,
					protected: false,
				},
			])
			const hooks = hooksWith(core)
			const connectionConfig = { readOnly: false }
			await hooks.onAuthenticate({
				connectionConfig,
				documentName: "doc1-branch1",
				request: {},
				requestHeaders: { cookie: "auth.session=abc" },
				requestParameters: currentClient(),
				token: "",
			})

			expect(connectionConfig.readOnly).toBe(false)
		})

		// y-prosemirror deletes every node its schema does not know, so a
		// client on an older schema would wipe the newer blocks
		it.for([
			{
				name: "carries no schema version",
				input: new URLSearchParams(),
			},
			{
				name: "is on an older schema",
				input: new URLSearchParams({
					schemaVersion: String(
						EDITOR_SCHEMA_VERSION - 1,
					),
				}),
			},
			{
				name: "sends a schema version that is not a whole number",
				input: new URLSearchParams({
					schemaVersion: "2.5",
				}),
			},
		])(
			"locks the connection when the client $name",
			async ({ input }, { expect }) => {
				const core = stubCore()
				const hooks = hooksWith(core)
				const connectionConfig = { readOnly: false }

				const result = await hooks.onAuthenticate({
					connectionConfig,
					documentName: "doc1-branch1",
					request: {},
					requestHeaders: {
						cookie: "auth.session=abc",
					},
					requestParameters: input,
					token: "",
				})

				expect(result).toEqual({
					session: SESSION,
					documentId: "doc1",
					documentName: "doc1-branch1",
					sweeps: 0,
				})
				expect(connectionConfig.readOnly).toBe(true)
				expect.soft(
					core.fetchDocumentRole,
				).toHaveBeenCalledTimes(1)
				expect.soft(
					core.fetchBranches,
				).toHaveBeenCalledTimes(0)
			},
		)

		// the server deploys first, so a client may already be on a newer
		// schema than the one it connects to
		it.for([
			{
				name: "the server's schema",
				input: EDITOR_SCHEMA_VERSION,
			},
			{
				name: "a newer schema",
				input: EDITOR_SCHEMA_VERSION + 1,
			},
		])(
			"leaves the connection writable for a client on $name",
			async ({ input }, { expect }) => {
				const core = stubCore()
				core.fetchBranches.mockResolvedValue([
					{
						branchId: "branch1",
						default: false,
						protected: false,
					},
				])
				const hooks = hooksWith(core)
				const connectionConfig = { readOnly: false }

				await hooks.onAuthenticate({
					connectionConfig,
					documentName: "doc1-branch1",
					request: {},
					requestHeaders: {
						cookie: "auth.session=abc",
					},
					requestParameters: new URLSearchParams({
						schemaVersion: String(input),
					}),
					token: "",
				})

				expect(connectionConfig.readOnly).toBe(false)
				expect.soft(
					core.fetchBranches,
				).toHaveBeenCalledTimes(1)
			},
		)

		it("verifies the user's document access with their own headers", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			await hooks.onAuthenticate({
				connectionConfig: { readOnly: false },
				documentName: "doc1-branch1",
				request: {},
				requestHeaders: { cookie: "auth.session=abc" },
				requestParameters: currentClient(),
				token: "",
			})

			expect(core.fetchDocumentRole).toHaveBeenCalledTimes(1)
			const [documentId, options] =
				core.fetchDocumentRole.mock.calls[0] ?? []
			expect(documentId).toBe("doc1")
			expect(options?.headers?.get("cookie")).toBe(
				"auth.session=abc",
			)
			// the branch is what says whether the connection may write
			expect.soft(core.fetchBranches).toHaveBeenCalledTimes(1)
		})

		it("rejects a connection with no session", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core, null)

			await expect(
				hooks.onAuthenticate({
					connectionConfig: { readOnly: false },
					documentName: "doc1-branch1",
					request: {},
					requestHeaders: {},
					requestParameters: currentClient(),
					token: "",
				}),
			).rejects.toThrow("not authenticated")
			expect(core.fetchDocumentRole).toHaveBeenCalledTimes(0)
		})

		// the e2e suite uses this token to drive the failure path
		// without having to break the session
		it("rejects the force-error token even with a valid session", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await expect(
				hooks.onAuthenticate({
					connectionConfig: { readOnly: false },
					documentName: "doc1-branch1",
					request: {},
					requestHeaders: {},
					requestParameters: currentClient(),
					token: "force-error",
				}),
			).rejects.toThrow("not authenticated")
			expect(core.fetchDocumentRole).toHaveBeenCalledTimes(0)
		})

		it.for([403, 404])(
			"refuses a document core answers %i for",
			async (status, { expect }) => {
				const core = stubCore()
				core.fetchDocumentRole.mockRejectedValue(
					coreFailure(status),
				)
				const hooks = hooksWith(core)

				await expect(
					hooks.onAuthenticate({
						connectionConfig: {
							readOnly: false,
						},
						documentName: "doc1-branch1",
						request: {},
						requestHeaders: {},
						requestParameters:
							currentClient(),
						token: "",
					}),
				).rejects.toThrow("not authenticated")
				expect(
					core.fetchDocumentRole,
				).toHaveBeenCalledTimes(1)
			},
		)

		it("propagates a failed access check", async ({ expect }) => {
			const failure = coreFailure(500)
			const core = stubCore()
			core.fetchDocumentRole.mockRejectedValue(failure)
			const hooks = hooksWith(core)

			await expect(
				hooks.onAuthenticate({
					connectionConfig: { readOnly: false },
					documentName: "doc1-branch1",
					request: {},
					requestHeaders: {},
					requestParameters: currentClient(),
					token: "",
				}),
			).rejects.toBe(failure)
		})
	})

	// handshake runs onAuthenticate for user-1 and calls during while the
	// session is still being read. It resolves to the context the
	// connection gets.
	async function handshake(
		hooks: ReturnType<typeof createDocumentHooks>,
		auth: ReturnType<typeof stubAuth>,
		during: () => void = () => undefined,
	) {
		let answer: (session: AuthSession) => void = () => undefined
		auth.getSession.mockReturnValueOnce(
			new Promise<AuthSession>((resolve) => {
				answer = resolve
			}),
		)

		const pending = hooks.onAuthenticate({
			connectionConfig: { readOnly: false },
			documentName: "doc1-branch1",
			request: {},
			requestHeaders: { cookie: "auth.session=abc" },
			requestParameters: currentClient(),
			token: "",
		})
		during()
		answer(SESSION)

		return pending
	}

	function writableSocket() {
		return { readOnly: false, webSocket: { close: vi.fn() } }
	}

	function hooksAndAuth() {
		const auth = stubAuth()
		const hooks = createDocumentHooks({
			auth,
			core: stubCore(),
			log: stubLog(),
		})

		return { hooks, auth }
	}

	describe("connected", () => {
		it("drops a connection whose user's connections were closed during its handshake", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth, () => {
				hooks.recordUserSweep("user-1")
			})
			const connection = writableSocket()

			await hooks.connected({ connection, context })

			expect(connection.readOnly).toBe(true)
			expect(connection.webSocket.close.mock.calls).toEqual([
				[4205, "Reset Connection"],
			])
		})

		it("drops a connection whose document's connections were closed during its handshake", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth, () => {
				hooks.recordDocumentSweep("doc1")
			})
			const connection = writableSocket()

			await hooks.connected({ connection, context })

			expect(connection.readOnly).toBe(true)
			expect(connection.webSocket.close.mock.calls).toEqual([
				[4205, "Reset Connection"],
			])
		})

		it("keeps a connection whose handshake started after the close", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			hooks.recordUserSweep("user-1")
			const context = await handshake(hooks, auth)
			const connection = writableSocket()

			await hooks.connected({ connection, context })

			expect(connection.readOnly).toBe(false)
			expect(
				connection.webSocket.close,
			).not.toHaveBeenCalled()
		})
	})

	describe("beforeHandleMessage", { concurrent: false }, () => {
		afterEach(() => {
			vi.useRealTimers()
		})

		it("refuses a message and drops the connection when the user's connections were closed during its handshake", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth, () => {
				hooks.recordUserSweep("user-1")
			})
			const connection = writableSocket()

			await expect(
				hooks.beforeHandleMessage({
					connection,
					context,
				}),
			).rejects.toThrow(
				"connections closed during the handshake",
			)
			expect.soft(connection.readOnly).toBe(true)
			expect.soft(
				connection.webSocket.close.mock.calls,
			).toEqual([[4205, "Reset Connection"]])
		})

		// the device that keeps a valid session reconnects after the
		// close, and that handshake must go through.
		it("lets a message through when the handshake started after the close", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			hooks.recordUserSweep("user-1")
			const context = await handshake(hooks, auth)
			const connection = writableSocket()

			await expect(
				hooks.beforeHandleMessage({
					connection,
					context,
				}),
			).resolves.toBeUndefined()
			expect.soft(connection.readOnly).toBe(false)
			expect.soft(
				connection.webSocket.close,
			).not.toHaveBeenCalled()
		})

		it("refuses a message and drops the connection when the document's connections were closed during its handshake", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth, () => {
				hooks.recordDocumentSweep("doc1")
			})
			const connection = writableSocket()

			await expect(
				hooks.beforeHandleMessage({
					connection,
					context,
				}),
			).rejects.toThrow(
				"connections closed during the handshake",
			)
			expect.soft(connection.readOnly).toBe(true)
			expect.soft(
				connection.webSocket.close.mock.calls,
			).toEqual([[4205, "Reset Connection"]])
		})

		it("lets a message through when another document's connections were closed during the handshake", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth, () => {
				hooks.recordDocumentSweep("doc2")
			})
			const connection = writableSocket()

			await expect(
				hooks.beforeHandleMessage({
					connection,
					context,
				}),
			).resolves.toBeUndefined()
			expect.soft(
				connection.webSocket.close,
			).not.toHaveBeenCalled()
		})

		it("refuses a message and drops the connection when the branch's connections were reset during its handshake", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth, () => {
				hooks.recordBranchSweep("doc1-branch1")
			})
			const connection = writableSocket()

			await expect(
				hooks.beforeHandleMessage({
					connection,
					context,
				}),
			).rejects.toThrow(
				"connections closed during the handshake",
			)
			expect.soft(connection.readOnly).toBe(true)
			expect.soft(
				connection.webSocket.close.mock.calls,
			).toEqual([[4205, "Reset Connection"]])
		})

		it("lets a message through when another user's connections were closed during the handshake", async ({
			expect,
		}) => {
			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth, () => {
				hooks.recordUserSweep("user-2")
			})
			const connection = writableSocket()

			await expect(
				hooks.beforeHandleMessage({
					connection,
					context,
				}),
			).resolves.toBeUndefined()
			expect.soft(
				connection.webSocket.close,
			).not.toHaveBeenCalled()
		})

		// core's direct connection has no session and no handshake.
		it("lets a message through on a connection without a session", async ({
			expect,
		}) => {
			const { hooks } = hooksAndAuth()
			hooks.recordUserSweep("user-1")
			const connection = writableSocket()

			await expect(
				hooks.beforeHandleMessage({
					connection,
					context: { system: true },
				}),
			).resolves.toBeUndefined()
			expect.soft(
				connection.webSocket.close,
			).not.toHaveBeenCalled()
		})

		it("refuses a message and drops the connection when a sweep occurs during session revalidation", async ({
			expect,
		}) => {
			const expiry = new Date("2026-01-01T00:05:00.000Z")

			vi.useFakeTimers()
			vi.setSystemTime(expiry)

			const { hooks, auth } = hooksAndAuth()
			const context = await handshake(hooks, auth)
			context.session = sessionExpiringAt(expiry)
			const pending =
				Promise.withResolvers<AuthSession | null>()
			auth.getSession.mockReturnValueOnce(pending.promise)
			const connection = writableSocket()

			const result = hooks.beforeHandleMessage({
				connection,
				context,
				requestHeaders: {},
			})
			hooks.recordUserSweep("user-1")
			pending.resolve(
				sessionExpiringAt(
					new Date("2026-01-01T00:10:00.000Z"),
				),
			)

			await expect(result).rejects.toThrow(
				"connections closed during the handshake",
			)
			expect.soft(connection.readOnly).toBe(true)
			expect.soft(
				connection.webSocket.close.mock.calls,
			).toEqual([[4205, "Reset Connection"]])
		})

		it("skips session lookup for an unexpired connection without changing its permissions", async ({
			expect,
		}) => {
			vi.useFakeTimers()
			vi.setSystemTime(new Date("2026-01-01T00:00:00.000Z"))

			const auth = stubAuth()
			const core = stubCore()
			const log = stubLog()
			const hooks = createDocumentHooks({
				auth,
				core,
				log,
			})
			const connection = {
				readOnly: true,
				context: {
					session: sessionExpiringAt(
						new Date(
							"2026-01-01T00:05:00.000Z",
						),
					),
				},
				webSocket: { close: vi.fn() },
			}

			await hooks.beforeHandleMessage({
				connection,
				requestHeaders: {
					cookie: "session=abc",
				},
			})
			await hooks.beforeHandleMessage({
				connection,
				requestHeaders: {
					cookie: "session=abc",
				},
			})

			expect(auth.getSession).toHaveBeenCalledTimes(0)
			expect(connection.readOnly).toBe(true)
			expect(
				connection.webSocket.close,
			).toHaveBeenCalledTimes(0)
			expectUnused(expect, core, log)
		})

		it("revalidates at the expiry boundary and caches the renewed session until its new expiry", async ({
			expect,
		}) => {
			const expiry = new Date("2026-01-01T00:05:00.000Z")
			const renewed = sessionExpiringAt(
				new Date("2026-01-01T00:10:00.000Z"),
			)

			vi.useFakeTimers()
			vi.setSystemTime(expiry)

			const auth = stubAuth(renewed)
			const core = stubCore()
			const log = stubLog()
			const hooks = createDocumentHooks({
				auth,
				core,
				log,
			})
			const connection = {
				readOnly: false,
				context: {
					session: sessionExpiringAt(expiry),
				},
				webSocket: { close: vi.fn() },
			}

			await hooks.beforeHandleMessage({
				connection,
				requestHeaders: { cookie: "session=abc" },
			})
			await hooks.beforeHandleMessage({
				connection,
				requestHeaders: { cookie: "session=abc" },
			})

			expect(auth.getSession.mock.calls).toEqual([
				[
					{
						headers: new Headers({
							cookie: "session=abc",
						}),
						query: { disableRefresh: true },
					},
				],
			])
			expect(connection.context.session).toBe(renewed)
			expect(connection.readOnly).toBe(false)
			expect(
				connection.webSocket.close,
			).toHaveBeenCalledTimes(0)
			expectUnused(expect, core, log)
		})

		it("rejects a message when session lookup fails", async ({
			expect,
		}) => {
			const expiry = new Date("2026-01-01T00:05:00.000Z")

			vi.useFakeTimers()
			vi.setSystemTime(new Date(expiry.getTime() + 1))

			const failure = Object.assign(
				new Error("lookup failed"),
				{ cookie: "secret" },
			)
			const auth = stubAuth()
			auth.getSession.mockRejectedValue(failure)
			const core = stubCore()
			const log = stubLog()
			const hooks = createDocumentHooks({
				auth,
				core,
				log,
			})
			const connection = {
				readOnly: true,
				context: { session: sessionExpiringAt(expiry) },
				webSocket: { close: vi.fn() },
			}

			await expect(
				hooks.beforeHandleMessage({
					connection,
					requestHeaders: {},
				}),
			).rejects.toBe(failure)

			expect(auth.getSession).toHaveBeenCalledTimes(1)
			expect(connection.readOnly).toBe(true)
			expect(connection.webSocket.close.mock.calls).toEqual([
				[4205, "Reset Connection"],
			])
			expectUnused(expect, core, log)
		})

		it.for([
			{
				name: "valid",
				input: sessionExpiringAt(
					new Date("2026-01-01T00:10:00.000Z"),
				),
				expected: "edit again",
			},
			{ name: "expired", input: null, expected: "" },
			{
				name: "non-null expired",
				input: sessionExpiringAt(
					new Date("2026-01-01T00:05:00.000Z"),
				),
				expected: "",
			},
		])(
			"applies an update only with a $name session",
			async ({ input, expected }, { expect }) => {
				const expiry = new Date(
					"2026-01-01T00:05:00.000Z",
				)

				vi.useFakeTimers()
				vi.setSystemTime(expiry)

				const pending =
					Promise.withResolvers<AuthSession | null>()
				const auth = stubAuth(input)
				auth.getSession.mockReturnValueOnce(
					pending.promise,
				)
				const core = stubCore()
				const log = stubLog()
				const hooks = createDocumentHooks({
					auth,
					core,
					log,
				})
				const document = new Document("doc1-branch1")
				const source = new Y.Doc()
				source.getText("test").insert(0, "edit")
				const firstUpdate =
					Y.encodeStateAsUpdate(source)
				const state = Y.encodeStateVector(source)
				source.getText("test").insert(4, " again")
				const secondUpdate = Y.encodeStateAsUpdate(
					source,
					state,
				)
				const socket = {
					send: vi.fn(),
					close: vi.fn(),
					readyState: 1,
				}
				const onClose = vi.fn()
				const connection = new Connection(
					socket,
					new Request("http://localhost"),
					document,
					"socket-1",
					{ session: sessionExpiringAt(expiry) },
				)
				connection.onClose(onClose)
				connection.beforeHandleMessage((connection) =>
					hooks.beforeHandleMessage({
						connection,
						requestHeaders: {},
					}),
				)
				const message = new OutgoingMessage(
					document.name,
				)
					.createSyncMessage()
					.writeUpdate(firstUpdate)
					.toUint8Array()
				const queuedMessage = new OutgoingMessage(
					document.name,
				)
					.createSyncMessage()
					.writeUpdate(secondUpdate)
					.toUint8Array()

				try {
					connection.handleMessage(message)
					connection.handleMessage(queuedMessage)

					expect(
						auth.getSession,
					).toHaveBeenCalledTimes(1)
					expect(
						document
							.getText("test")
							.toJSON(),
					).toBe("")
					pending.resolve(input)
					await connection.waitForPendingMessages()

					expect(
						document
							.getText("test")
							.toJSON(),
					).toBe(expected)
					expect(
						auth.getSession,
					).toHaveBeenCalledTimes(1)
					expect(
						document.hasConnection(
							connection,
						),
					).toBe(Boolean(expected))
					expect(socket.close.mock.calls).toEqual(
						expected
							? []
							: [
									[
										4205,
										"Reset Connection",
									],
								],
					)
					expect(onClose.mock.calls).toEqual(
						expected
							? []
							: [
									[
										document,
										{
											code: 4205,
											reason: "Reset Connection",
										},
									],
								],
					)
					expectUnused(expect, core, log)
				} finally {
					connection.close()
					document.destroy()
					source.destroy()
				}
			},
		)
	})

	describe("afterLoadDocument", () => {
		it("credits nobody for a change to comments alone", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const doc = seededDocument()
			await hooks.afterLoadDocument({ document: doc })

			const origin = applyRemote(doc, (client) => {
				contentText(client).format(0, 7, {
					"comment--Q29tbWVu": {
						commentId: "c1",
					},
				})
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
				transactionOrigin: origin,
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: doc,
			})

			const update =
				core.storeBranchContent.mock.calls[0]?.[2]
			expect(update?.authors).toEqual([])
			expect(update?.editors).toEqual([])
			expect(update?.renamer).toBeNull()
		})

		it("credits a title change to its renamer, not as an edit", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const doc = seededDocument()
			await hooks.afterLoadDocument({ document: doc })

			const origin = applyRemote(doc, (client) => {
				titleText(client).insert(0, "New ")
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
				transactionOrigin: origin,
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: doc,
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: doc,
			})

			const first = core.storeBranchContent.mock.calls[0]?.[2]
			expect(first?.authors).toEqual(["user-1"])
			expect(first?.editors).toEqual([])
			expect(first?.renamer).toEqual({
				userId: "user-1",
				kind: "user",
				clientId: null,
			})
			expect(first?.iconChanger).toBeNull()
			// the renamer belongs to the window its persist closed.
			expect.soft(
				core.storeBranchContent.mock.calls[1]?.[2]
					.renamer,
			).toBeNull()
		})

		it("credits an icon change to its changer, not as an edit", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const doc = seededDocument()
			await hooks.afterLoadDocument({ document: doc })

			const origin = applyRemote(doc, (client) => {
				const icon = client.getText("icon")

				icon.delete(0, icon.length)
				icon.insert(0, "lucide:book")
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
				transactionOrigin: origin,
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: doc,
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: doc,
			})

			const update =
				core.storeBranchContent.mock.calls[0]?.[2]
			expect(update?.authors).toEqual(["user-1"])
			expect(update?.editors).toEqual([])
			expect(update?.renamer).toBeNull()
			expect(update?.iconChanger).toEqual({
				userId: "user-1",
				kind: "user",
				clientId: null,
			})
			// the changer belongs to the window its persist closed.
			expect.soft(
				core.storeBranchContent.mock.calls[1]?.[2]
					.iconChanger,
			).toBeNull()
		})

		// yjs tidies the formatting of a text that receives a remote
		// change in a transaction of its own, with no origin.
		it("credits typing into formatted text without failing", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const doc = seededDocument()
			await hooks.afterLoadDocument({ document: doc })

			applyRemote(doc, (client) => {
				contentText(client).format(0, 7, { bold: {} })
			})
			const origin = applyRemote(doc, (client) => {
				contentText(client).insert(3, "x")
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
				transactionOrigin: origin,
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: doc,
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.editors,
			).toEqual([
				{
					userId: "user-1",
					kind: "user",
					clientId: null,
				},
			])
		})
	})

	describe("onChange", () => {
		it("records the editing user as an author of the next persist", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.authors,
			).toEqual(["user-1"])
		})

		it("records each editor once", async ({ expect }) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onChange({
				context: {
					session: {
						...SESSION,
						user: { id: "user-2" },
					},
				},
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.authors,
			).toEqual(["user-1", "user-2"])
		})

		it("moves the latest editor to the end", async ({ expect }) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onChange({
				context: {
					session: {
						...SESSION,
						user: { id: "user-2" },
					},
				},
				documentName: "doc1-branch1",
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.authors,
			).toEqual(["user-2", "user-1"])
		})

		it("records the user a direct connection acts for", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { userId: "user-3" },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.authors,
			).toEqual(["user-3"])
		})

		it("credits a socket edit to the user", async ({ expect }) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: {
					session: SESSION,
					actor: {
						kind: "mcp",
						clientId: "client-1",
					},
				},
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.editors,
			).toEqual([
				{
					userId: "user-1",
					kind: "user",
					clientId: null,
				},
			])
		})

		it("credits a batch to the agent it was made for", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: {
					userId: "user-3",
					actor: {
						kind: "mcp",
						clientId: "client-1",
					},
				},
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.editors,
			).toEqual([
				{
					userId: "user-3",
					kind: "mcp",
					clientId: "client-1",
				},
			])
		})

		it("credits one person's edits through each client apart", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onChange({
				context: {
					userId: "user-1",
					actor: {
						kind: "mcp",
						clientId: "client-1",
					},
				},
				documentName: "doc1-branch1",
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.editors,
			).toEqual([
				{
					userId: "user-1",
					kind: "mcp",
					clientId: "client-1",
				},
				{
					userId: "user-1",
					kind: "user",
					clientId: null,
				},
			])
			expect.soft(
				core.storeBranchContent.mock.calls[0]?.[2]
					.authors,
			).toEqual(["user-1"])
		})

		it("credits people who take turns once each, the latest last", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			for (const userId of ["user-1", "user-2", "user-1"]) {
				await hooks.onChange({
					context: { userId },
					documentName: "doc1-branch1",
				})
			}

			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			const update =
				core.storeBranchContent.mock.calls[0]?.[2]
			expect(update?.authors).toEqual(["user-2", "user-1"])
			expect(update?.editors).toEqual([
				{
					userId: "user-2",
					kind: "user",
					clientId: null,
				},
				{
					userId: "user-1",
					kind: "user",
					clientId: null,
				},
			])
		})

		it("orders editors by their latest edit when their changes differ", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const doc = seededDocument()
			await hooks.afterLoadDocument({ document: doc })

			const change = (
				userId: string,
				apply: (client: Y.Doc) => void,
			) =>
				hooks.onChange({
					context: { userId },
					documentName: "doc1-branch1",
					transactionOrigin: applyRemote(
						doc,
						apply,
					),
				})
			const edit = (client: Y.Doc) => {
				contentText(client).insert(0, "New ")
			}

			await change("user-1", edit)
			await change("user-2", (client) => {
				edit(client)
				titleText(client).insert(0, "New ")
			})
			await change("user-1", edit)
			await change("user-2", edit)
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: doc,
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.editors,
			).toEqual([
				{
					userId: "user-1",
					kind: "user",
					clientId: null,
				},
				{
					userId: "user-2",
					kind: "user",
					clientId: null,
				},
			])
		})

		it("credits a repeat made during a failed persist once, as the latest", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const failing = Promise.withResolvers<never>()
			core.storeBranchContent.mockReturnValueOnce(
				failing.promise,
			)

			const change = (userId: string) =>
				hooks.onChange({
					context: { userId },
					documentName: "doc1-branch1",
				})
			const store = {
				documentName: "doc1-branch1",
				document: seededDocument(),
			}

			await change("user-1")
			await change("user-2")

			const failed = hooks.onStoreDocument(store)
			await change("user-1")
			failing.reject(new Error("core unreachable"))
			await expect(failed).rejects.toThrow("core unreachable")

			await hooks.onStoreDocument(store)

			const retry = core.storeBranchContent.mock.calls[1]?.[2]
			expect(retry?.authors).toEqual(["user-2", "user-1"])
			expect(retry?.editors).toEqual([
				{
					userId: "user-2",
					kind: "user",
					clientId: null,
				},
				{
					userId: "user-1",
					kind: "user",
					clientId: null,
				},
			])
		})

		it("credits nobody on a second persist with no edits between", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[1]?.[2]
					.editors,
			).toEqual([])
		})

		it("ignores a change carrying no session", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: null,
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.authors,
			).toEqual([])
		})

		it("keeps each document's editors separate", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc2-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.authors,
			).toEqual([])
		})
	})

	describe("onLoadDocument", () => {
		it("restores the stored Yjs state when core has one", async ({
			expect,
		}) => {
			const stored = seededDocument("Stored name")
			const core = stubCore()
			core.fetchBranchContent.mockResolvedValue({
				documentName: "Stored name",
				content: { type: "doc", content: [] },
				icon: "lucide:file",
				rawContent: Buffer.from(
					Y.encodeStateAsUpdate(stored),
				).toString("base64"),
			})
			const hooks = hooksWith(core)
			const ydoc = await hooks.onLoadDocument({
				documentName: "doc1-branch1",
			})

			expect(fragmentXml(ydoc, "content")).toContain(
				"Restart it",
			)
			// the state is already persisted; writing it back would
			// only churn the row
			expect(core.storeBranchContent).toHaveBeenCalledTimes(0)
		})

		it("seeds a branch that has never been opened from its stored content", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranchContent.mockResolvedValue({
				documentName: "Runbook",
				content: {
					type: "doc",
					content: [
						{
							type: "paragraph",
							attrs: { uid: "p1" },
							content: [
								{
									type: "text",
									text: "From core",
								},
							],
						},
					],
				},
				icon: "lucide:file",
				rawContent: null,
			})
			const hooks = hooksWith(core)
			const ydoc = await hooks.onLoadDocument({
				documentName: "doc1-branch1",
			})

			expect(fragmentXml(ydoc, "content")).toContain(
				"From core",
			)
			expect(ydoc.getText("icon").toJSON()).toBe(
				"lucide:file",
			)
		})

		// without this the next restart would build a second Y.Doc with
		// a different clientID, whose state CRDT-merges with the
		// reconnecting clients' and duplicates every block
		it("persists the seeded state immediately as a system write", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			await hooks.onLoadDocument({
				documentName: "doc1-branch1",
			})

			expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
			const [documentId, branchId, update] =
				core.storeBranchContent.mock.calls[0] ?? []
			expect(documentId).toBe("doc1")
			expect(branchId).toBe("branch1")
			expect(update?.system).toBe(true)
			expect(update?.authors).toEqual([])
			expect(update?.rawContent).not.toBe("")
		})

		it("falls back to a placeholder when the stored content is not a document", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranchContent.mockResolvedValue({
				documentName: "Runbook",
				content: { type: "fragment" },
				icon: "lucide:file",
				rawContent: null,
			})
			const hooks = hooksWith(core)
			const ydoc = await hooks.onLoadDocument({
				documentName: "doc1-branch1",
			})

			expect(fragmentXml(ydoc, "content")).toContain(
				"Hello World!",
			)
		})

		// a row with no content at all is broken, not empty. Seeding a
		// placeholder would persist over whatever it should have held.
		it.for([
			{ name: "null", input: null },
			{ name: "absent", input: undefined },
		])(
			"fails the load when the stored content is $name",
			async ({ input }, { expect }) => {
				const core = stubCore()
				core.fetchBranchContent.mockResolvedValue({
					documentName: "Runbook",
					content: input,
					icon: "lucide:file",
					rawContent: null,
				})
				const hooks = hooksWith(core)

				await expect(
					hooks.onLoadDocument({
						documentName: "doc1-branch1",
					}),
				).rejects.toThrow(
					"document doc1 branch branch1 has no stored content",
				)
				expect(
					core.storeBranchContent,
				).toHaveBeenCalledTimes(0)
			},
		)

		it("resolves the default branch before asking for its content", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranches.mockResolvedValue([
				{
					branchId: "branch-1",
					default: true,
					protected: false,
				},
			])
			const hooks = hooksWith(core)
			await hooks.onLoadDocument({
				documentName: "doc1-default",
			})

			expect(core.fetchBranchContent).toHaveBeenCalledWith(
				"doc1",
				"branch-1",
			)
		})

		// the editor is already usable at this point; failing the load
		// would disconnect the client over a write it can retry
		it("still returns the document when persisting the seed fails", async ({
			expect,
		}) => {
			const core = stubCore()
			core.storeBranchContent.mockRejectedValue(
				new Error("core unreachable"),
			)
			const hooks = hooksWith(core)
			const ydoc = await hooks.onLoadDocument({
				documentName: "doc1-branch1",
			})

			expect(ydoc).toBeInstanceOf(Y.Doc)
		})

		it("propagates a failed content fetch", async ({ expect }) => {
			const failure = Object.assign(
				new Error("core unreachable"),
				{
					config: { url: "http://core:8080" },
				},
			)
			const core = stubCore()
			core.fetchBranchContent.mockRejectedValue(failure)
			const hooks = hooksWith(core)

			await expect(
				hooks.onLoadDocument({
					documentName: "doc1-branch1",
				}),
			).rejects.toBe(failure)
		})
	})

	describe("onStoreDocument", () => {
		// the branch resolves over the network, so the document can
		// change while the persist waits for it.
		it("stores the document as it was when the window closed", async ({
			expect,
		}) => {
			const core = stubCore()
			const branches =
				Promise.withResolvers<BranchSummary[]>()
			core.fetchBranches.mockReturnValue(branches.promise)
			const hooks = hooksWith(core)
			const doc = seededDocument()
			await hooks.afterLoadDocument({ document: doc })
			const stored = hooks.onStoreDocument({
				documentName: "doc1-default",
				document: doc,
			})

			const origin = applyRemote(doc, (client) => {
				titleText(client).insert(0, "New ")
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-default",
				transactionOrigin: origin,
			})
			branches.resolve([
				{
					branchId: "branch1",
					default: true,
					protected: false,
				},
			])
			await stored
			await hooks.onStoreDocument({
				documentName: "doc1-default",
				document: doc,
			})

			const first = core.storeBranchContent.mock.calls[0]?.[2]
			const second =
				core.storeBranchContent.mock.calls[1]?.[2]
			expect(first?.name).toBe("Runbook")
			expect(first?.renamer).toBeNull()
			expect(second?.name).toBe("New Runbook")
			expect(second?.renamer).toEqual({
				userId: "user-1",
				kind: "user",
				clientId: null,
			})
		})

		it("persists the document's name, icon and content as a user write", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument("Runbook"),
			})

			expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
			const [documentId, branchId, update] =
				core.storeBranchContent.mock.calls[0] ?? []
			expect(documentId).toBe("doc1")
			expect(branchId).toBe("branch1")
			expect(update?.name).toBe("Runbook")
			expect(update?.icon).toBe("lucide:file")
			expect(update?.system).toBe(false)
			expect(update?.rawContent).not.toBe("")
		})

		it("persists content the transformer can read back", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const document = seededDocument()
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document,
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.content,
			).toEqual(transformer.fromYdoc(document, "content"))
		})

		// the authors field is who edited during this persist, so it
		// starts empty again after every write
		it("sends no authors on a second persist with no edits between", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[1]?.[2]
					.authors,
			).toEqual([])
		})

		it("names an untitled document rather than persisting an empty name", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: connectedDocument(),
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2].name,
			).toBe("Untitled Document")
		})

		it("persists as core's own write when only core changed the document", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const document = seededDocument()

			await hooks.onChange({
				context: { system: true },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document,
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.system,
			).toBe(true)
		})

		// core's permission covers the change core made, not whatever
		// else happened to be pending in the same window
		it("persists as an ordinary write when an edit shares the window", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const document = seededDocument()

			await hooks.onChange({
				context: { system: true },
				documentName: "doc1-branch1",
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document,
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.system,
			).toBe(false)
		})

		it("persists the next window on its own provenance", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const document = seededDocument()

			await hooks.onChange({
				context: { system: true },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document,
			})
			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document,
			})

			expect(
				core.storeBranchContent.mock.calls[1]?.[2]
					.system,
			).toBe(false)
		})

		// a direct connection stores on disconnect even when its batch
		// changed nothing, so the window has no provenance of its own
		it.for([
			{
				name: "a system connection",
				input: { system: true },
				expected: true,
			},
			{
				name: "an ordinary connection",
				input: { userId: "user-1" },
				expected: false,
			},
			{
				name: "no connection context",
				input: undefined,
				expected: false,
			},
		])(
			"persists an unchanged window with the permission of $name",
			async ({ input, expected }, { expect }) => {
				const core = stubCore()
				const hooks = hooksWith(core)

				await hooks.onStoreDocument({
					documentName: "doc1-branch1",
					document: seededDocument(),
					lastContext: input,
				})

				expect(
					core.storeBranchContent.mock
						.calls[0]?.[2].system,
				).toBe(expected)
			},
		)

		it("persists an edited window as an ordinary write whoever stores it", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)

			await hooks.onChange({
				context: { session: SESSION },
				documentName: "doc1-branch1",
			})
			await hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document: seededDocument(),
				lastContext: { system: true },
			})

			expect(
				core.storeBranchContent.mock.calls[0]?.[2]
					.system,
			).toBe(false)
		})

		it.for([
			{
				name: "a user's edit",
				failed: { session: SESSION },
				later: undefined,
				expected: false,
			},
			{
				name: "a user's edit that core changed since",
				failed: { session: SESSION },
				later: { system: true },
				expected: false,
			},
			{
				name: "core's change",
				failed: { system: true },
				later: undefined,
				expected: true,
			},
			{
				name: "core's change that a user edited since",
				failed: { system: true },
				later: { session: SESSION },
				expected: false,
			},
		])(
			"retries $name with the right permission",
			async ({ failed, later, expected }, { expect }) => {
				const core = stubCore()
				core.storeBranchContent.mockRejectedValueOnce(
					new Error("core unreachable"),
				)
				const hooks = hooksWith(core)
				const store = {
					documentName: "doc1-branch1",
					document: seededDocument(),
					lastContext: { system: true },
				}

				await hooks.onChange({
					context: failed,
					documentName: "doc1-branch1",
				})
				await expect(
					hooks.onStoreDocument(store),
				).rejects.toThrow("core unreachable")

				if (later) {
					await hooks.onChange({
						context: later,
						documentName: "doc1-branch1",
					})
				}

				await hooks.onStoreDocument(store)

				expect(
					core.storeBranchContent.mock
						.calls[1]?.[2].system,
				).toBe(expected)
			},
		)

		it.for([
			{ name: "while the store runs", whileRunning: true },
			{ name: "after the store failed", whileRunning: false },
		])(
			"credits everyone on a retry with a change $name",
			async ({ whileRunning }, { expect }) => {
				const core = stubCore()
				const failing =
					Promise.withResolvers<undefined>()
				core.storeBranchContent.mockReturnValueOnce(
					failing.promise,
				)
				const hooks = hooksWith(core)
				const doc = seededDocument()
				await hooks.afterLoadDocument({ document: doc })
				const store = {
					documentName: "doc1-branch1",
					document: doc,
					lastContext: { system: true },
				}
				const change = (
					userId: string,
					apply?: (client: Y.Doc) => void,
				) =>
					hooks.onChange({
						context: {
							session: {
								...SESSION,
								user: {
									...SESSION.user,
									id: userId,
								},
							},
						},
						documentName: "doc1-branch1",
						transactionOrigin:
							apply &&
							applyRemote(doc, apply),
					})
				const rename = (client: Y.Doc) => {
					titleText(client).insert(0, "New ")
				}

				await change("user-1")
				await change("user-2", rename)
				await change("user-2", (client) => {
					client.getText("icon").insert(0, "new")
				})

				const failed = hooks.onStoreDocument(store)
				if (whileRunning) {
					await change("user-1", rename)
				}

				failing.reject(new Error("core unreachable"))
				await expect(failed).rejects.toThrow(
					"core unreachable",
				)

				if (!whileRunning) {
					await change("user-1", rename)
				}

				await hooks.onStoreDocument(store)
				await hooks.onStoreDocument(store)

				const user = (userId: string) => ({
					userId,
					kind: "user",
					clientId: null,
				})
				const retry =
					core.storeBranchContent.mock
						.calls[1]?.[2]
				expect(retry?.authors).toEqual([
					"user-2",
					"user-1",
				])
				expect(retry?.editors).toEqual([user("user-1")])
				expect(retry?.renamer).toEqual(user("user-1"))
				expect(retry?.iconChanger).toEqual(
					user("user-2"),
				)
				expect(retry?.system).toBe(false)
				// a saved window is not credited again.
				const next =
					core.storeBranchContent.mock
						.calls[2]?.[2]
				expect(next?.authors).toEqual([])
				expect(next?.editors).toEqual([])
				expect(next?.renamer).toBeNull()
				expect(next?.iconChanger).toBeNull()
			},
		)

		// rethrowing is what makes hocuspocus keep the document, and its
		// unsaved changes, in memory
		it("warns the connected editors and rethrows when the persist fails", async ({
			expect,
		}) => {
			const core = stubCore()
			core.storeBranchContent.mockRejectedValue(
				new Error("core unreachable"),
			)
			const hooks = hooksWith(core)
			const document = seededDocument()

			await expect(
				hooks.onStoreDocument({
					documentName: "doc1-branch1",
					document,
				}),
			).rejects.toThrow("core unreachable")

			expect(
				document.broadcastStateless,
			).toHaveBeenCalledWith(
				JSON.stringify({
					type: "error",
					code: "hocuspocus.store_failed",
				}),
			)
		})

		it("stops without an error when core no longer has the branch", async ({
			expect,
		}) => {
			const core = stubCore()
			core.storeBranchContent.mockRejectedValue(
				coreFailure(404),
			)
			const hooks = hooksWith(core)
			const document = seededDocument()

			await expect(
				hooks.onStoreDocument({
					documentName: "doc1-branch1",
					document,
				}),
			).resolves.toBeUndefined()

			expect.soft(
				core.storeBranchContent,
			).toHaveBeenCalledTimes(1)
			expect.soft(
				document.broadcastStateless,
			).toHaveBeenCalledTimes(0)
		})

		// a deleted document takes its branches with it, so core lists
		// none instead of answering 404
		it("stops without an error when the document was deleted", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranches.mockResolvedValue([])
			const hooks = hooksWith(core)
			const document = seededDocument()

			await expect(
				hooks.onStoreDocument({
					documentName: "doc1-default",
					document,
				}),
			).resolves.toBeUndefined()

			expect.soft(core.fetchBranches).toHaveBeenCalledWith(
				"doc1",
			)
			expect.soft(
				core.storeBranchContent,
			).toHaveBeenCalledTimes(0)
			expect.soft(
				document.broadcastStateless,
			).toHaveBeenCalledTimes(0)
		})

		it("warns the connected editors when the branch cannot be resolved", async ({
			expect,
		}) => {
			const core = stubCore()
			core.fetchBranches.mockResolvedValue([
				{
					branchId: "branch-2",
					default: false,
					protected: false,
				},
			])
			const hooks = hooksWith(core)
			const document = seededDocument()

			await expect(
				hooks.onStoreDocument({
					documentName: "doc1-default",
					document,
				}),
			).rejects.toThrow()

			expect(
				document.broadcastStateless,
			).toHaveBeenCalledTimes(1)
			expect(core.storeBranchContent).toHaveBeenCalledTimes(0)
		})
	})

	describe("flushDocument", () => {
		// a server holding one open document whose store may be pending
		// or running. executeNow stands in for hocuspocus running the
		// debounced store: it calls the hook the way the server would,
		// catching what the hook throws.
		function stubServer(
			hooks: ReturnType<typeof hooksWith>,
			document: ConnectedDocument | null,
			state: "pending" | "running" | "idle",
		) {
			const documents = new Map<string, ConnectedDocument>()
			if (document) {
				documents.set("doc1-branch1", document)
			}

			const executeNow = vi.fn(() =>
				document
					? hooks
							.onStoreDocument({
								documentName:
									"doc1-branch1",
								document,
							})
							.catch(() => undefined)
					: undefined,
			)

			return {
				server: {
					documents,
					debouncer: {
						isDebounced: () =>
							state === "pending",
						isCurrentlyExecuting: () =>
							state === "running",
						executeNow,
					},
				},
				executeNow,
				retryFailedStore: async () => {
					await executeNow()
				},
			}
		}

		it("runs the pending store now and resolves once core has it", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const { server, executeNow, retryFailedStore } =
				stubServer(
					hooks,
					seededDocument("Runbook"),
					"pending",
				)
			await hooks.flushDocument(
				server,
				"doc1-branch1",
				retryFailedStore,
			)

			expect(executeNow).toHaveBeenCalledWith(
				"onStoreDocument-doc1-branch1",
			)
			expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
			const [, , update] =
				core.storeBranchContent.mock.calls[0] ?? []
			expect(update?.name).toBe("Runbook")
		})

		it("leaves a document that is not open alone", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const { server, executeNow, retryFailedStore } =
				stubServer(hooks, null, "pending")
			await hooks.flushDocument(
				server,
				"doc1-branch1",
				retryFailedStore,
			)

			expect(executeNow).toHaveBeenCalledTimes(0)
			expect(core.storeBranchContent).toHaveBeenCalledTimes(0)
		})

		it("leaves a document with nothing pending alone", async ({
			expect,
		}) => {
			const core = stubCore()
			const hooks = hooksWith(core)
			const { server, executeNow, retryFailedStore } =
				stubServer(hooks, seededDocument(), "idle")
			await hooks.flushDocument(
				server,
				"doc1-branch1",
				retryFailedStore,
			)

			expect(executeNow).toHaveBeenCalledTimes(0)
			expect(core.storeBranchContent).toHaveBeenCalledTimes(0)
		})

		// the store hook swallows the failure to warn the editors; the
		// flush is the one caller that needs to see it.
		it("rejects with the store's failure and still warns the editors", async ({
			expect,
		}) => {
			const core = stubCore()
			core.storeBranchContent.mockRejectedValue(
				new Error("core unreachable"),
			)
			const hooks = hooksWith(core)
			const document = seededDocument()
			const { server, retryFailedStore } = stubServer(
				hooks,
				document,
				"pending",
			)

			await expect(
				hooks.flushDocument(
					server,
					"doc1-branch1",
					retryFailedStore,
				),
			).rejects.toThrow("core unreachable")
			expect(
				document.broadcastStateless,
			).toHaveBeenCalledWith(
				JSON.stringify({
					type: "error",
					code: "hocuspocus.store_failed",
				}),
			)
		})

		it("waits for a store already in flight", async ({
			expect,
		}) => {
			const core = stubCore()
			let finish: () => void = () => undefined
			core.storeBranchContent.mockReturnValue(
				new Promise<void>((resolve) => {
					finish = resolve
				}),
			)
			const hooks = hooksWith(core)
			const document = seededDocument()
			const { server, executeNow, retryFailedStore } =
				stubServer(hooks, document, "running")
			const inFlight = hooks.onStoreDocument({
				documentName: "doc1-branch1",
				document,
			})

			let flushed = false
			const flush = hooks
				.flushDocument(
					server,
					"doc1-branch1",
					retryFailedStore,
				)
				.then(() => {
					flushed = true
				})
			await Promise.resolve()

			expect(flushed).toBe(false)
			finish()
			await Promise.all([inFlight, flush])
			expect(flushed).toBe(true)
			expect(executeNow).toHaveBeenCalledTimes(0)
			expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
		})

		// a persist that failed before the flush was asked for is not
		// the flush's answer: nothing is pending, so nothing is awaited.
		it("does not report a failure that predates it", async ({
			expect,
		}) => {
			const core = stubCore()
			core.storeBranchContent.mockRejectedValueOnce(
				new Error("core unreachable"),
			)
			const hooks = hooksWith(core)
			const document = seededDocument()
			await expect(
				hooks.onStoreDocument({
					documentName: "doc1-branch1",
					document,
				}),
			).rejects.toThrow("core unreachable")
			const { server, retryFailedStore } = stubServer(
				hooks,
				document,
				"idle",
			)

			await expect(
				hooks.flushDocument(
					server,
					"doc1-branch1",
					retryFailedStore,
				),
			).resolves.toBeUndefined()
		})
	})
})

describe("resetConnections", () => {
	// socket builds a writable connection whose close records whether the
	// connection was already read-only when its socket was closed.
	function socket() {
		const connection = {
			readOnly: false,
			readOnlyAtClose: undefined as boolean | undefined,
			context: undefined,
			webSocket: {
				close: vi.fn(() => {
					connection.readOnlyAtClose =
						connection.readOnly
				}),
			},
		}

		return connection
	}

	// the provider reopens a document after losing its socket, which is
	// what makes it authenticate again and pick up the branch's new
	// permission
	it("closes every client's socket with the reset code", ({ expect }) => {
		const first = socket()
		const second = socket()
		const server = {
			documents: new Map([
				[
					"doc1-branch1",
					{
						connections: new Map([
							[first, {}],
							[second, {}],
						]),
					},
				],
			]),
		}

		resetConnections(server, "doc1-branch1")

		// an update that arrives before the socket reports the close is
		// refused, so the connection turns read-only before the close.
		for (const connection of [first, second]) {
			expect(connection.webSocket.close.mock.calls).toEqual([
				[4205, "Reset Connection"],
			])
			expect(connection.readOnlyAtClose).toBe(true)
			expect(connection.readOnly).toBe(true)
		}
	})

	it("leaves other documents' sockets alone", ({ expect }) => {
		const other = socket()
		const server = {
			documents: new Map([
				[
					"doc1-branch2",
					{ connections: new Map([[other, {}]]) },
				],
			]),
		}
		resetConnections(server, "doc1-branch1")

		expect(other.webSocket.close).toHaveBeenCalledTimes(0)
		expect(other.readOnly).toBe(false)
	})
})

describe("closeDocumentConnections", () => {
	function socket() {
		return {
			readOnly: false,
			context: undefined,
			webSocket: { close: vi.fn() },
		}
	}

	it("closes the sockets on every branch of the document with the reset code", ({
		expect,
	}) => {
		const draft = socket()
		const main = socket()
		const other = socket()
		const server = {
			documents: new Map([
				[
					"doc1-draft",
					{ connections: new Map([[draft, {}]]) },
				],
				[
					"doc1-default",
					{ connections: new Map([[main, {}]]) },
				],
				[
					"doc2-default",
					{ connections: new Map([[other, {}]]) },
				],
			]),
		}
		closeDocumentConnections(server, "doc1")

		for (const connection of [draft, main]) {
			expect(connection.webSocket.close.mock.calls).toEqual([
				[4205, "Reset Connection"],
			])
		}

		expect.soft(other.webSocket.close).toHaveBeenCalledTimes(0)
	})
})

describe("closeUserConnections", () => {
	// socket builds a writable connection held by the given user, whose
	// close records whether it was already read-only when closed.
	function socket(userId: string) {
		const connection = {
			readOnly: false,
			readOnlyAtClose: undefined as boolean | undefined,
			context: {
				session: {
					user: { id: userId },
					session: {
						activeOrganizationId: "org-1",
					},
				},
			} as { session?: AuthSession } | undefined,
			webSocket: {
				close: vi.fn(() => {
					connection.readOnlyAtClose =
						connection.readOnly
				}),
			},
		}

		return connection
	}

	it("closes the user's sockets on every document with the reset code", ({
		expect,
	}) => {
		const first = socket("user-1")
		const second = socket("user-1")
		const other = socket("user-2")
		const server = {
			documents: new Map([
				[
					"doc1-branch1",
					{
						connections: new Map([
							[first, {}],
							[other, {}],
						]),
					},
				],
				[
					"doc2-default",
					{
						connections: new Map([
							[second, {}],
						]),
					},
				],
			]),
		}
		closeUserConnections(server, "user-1")

		for (const connection of [first, second]) {
			expect(connection.webSocket.close.mock.calls).toEqual([
				[4205, "Reset Connection"],
			])
			expect(connection.readOnlyAtClose).toBe(true)
		}

		expect.soft(other.webSocket.close).toHaveBeenCalledTimes(0)
		expect.soft(other.readOnly).toBe(false)
	})

	// a direct connection, like core's own edits, carries no session.
	it("skips a connection without a session", ({ expect }) => {
		const direct = socket("user-1")
		direct.context = undefined
		const server = {
			documents: new Map([
				[
					"doc1-branch1",
					{
						connections: new Map([
							[direct, {}],
						]),
					},
				],
			]),
		}
		closeUserConnections(server, "user-1")

		expect(direct.webSocket.close).toHaveBeenCalledTimes(0)
		expect(direct.readOnly).toBe(false)
	})
})

describe("createHocuspocus", () => {
	it("sends the hocuspocus logger's per-connection lines out at DEBUG", ({
		expect,
	}) => {
		const log = stubLog()
		const { instance } = createHocuspocus({
			auth: stubAuth(),
			core: stubCore(),
			log,
		})
		// the extension keeps its sink in its own configuration; the
		// server exposes no other way to reach it.
		const logger = instance.configuration.extensions[0] as {
			configuration: { log: (...args: unknown[]) => void }
		}
		logger.configuration.log("onStoreDocument", "doc-1")

		expect(log.debug.mock.calls).toEqual([
			["onStoreDocument doc-1"],
		])
		expect(log.info.mock.calls).toEqual([])
	})

	it("wires the document hooks onto the server", ({ expect }) => {
		const { instance } = createHocuspocus({
			auth: stubAuth(),
			core: stubCore(),
			log: stubLog(),
		})

		expect(typeof instance.configuration.onAuthenticate).toBe(
			"function",
		)
		expect(typeof instance.configuration.onLoadDocument).toBe(
			"function",
		)
		expect(typeof instance.configuration.onStoreDocument).toBe(
			"function",
		)
	})

	it.for([
		{
			name: "onLoadDocument" as const,
			setup: (core: StubCore) => {
				const failure = new Error("core unreachable")
				failure.stack =
					"Error: core unreachable\n    at originalLoadFailure"
				core.fetchBranchContent.mockRejectedValue(
					failure,
				)

				return {
					payload: {
						documentName: "doc1-branch1",
					},
					expectedMessage:
						"onLoadDocument failed: core unreachable",
					expectedStack: failure.stack,
				}
			},
		},
		{
			name: "onStoreDocument" as const,
			setup: (core: StubCore) => {
				const failure = new Error("core unreachable")
				failure.stack =
					"Error: core unreachable\n    at originalStoreFailure"
				core.storeBranchContent.mockRejectedValue(
					failure,
				)

				return {
					payload: {
						documentName: "doc1-branch1",
						document: seededDocument(),
					},
					expectedMessage:
						"onStoreDocument failed: core unreachable",
					expectedStack: failure.stack,
				}
			},
		},
		{
			name: "onAuthenticate" as const,
			setup: (
				_core: StubCore,
				auth: ReturnType<typeof stubAuth>,
			) => {
				auth.getSession.mockRejectedValue(
					"plain string failure",
				)

				return {
					payload: {
						connectionConfig: {
							readOnly: false,
						},
						documentName: "doc1-branch1",
						request: {},
						requestHeaders: {},
						requestParameters:
							currentClient(),
						token: "token",
					},
					expectedMessage:
						"onAuthenticate failed: plain string failure",
					expectedStack: "plain string failure",
				}
			},
		},
		{
			name: "beforeHandleMessage" as const,
			setup: (
				_core: StubCore,
				auth: ReturnType<typeof stubAuth>,
			) => {
				const failure = Object.assign(
					new Error("lookup failed"),
					{ cookie: "secret" },
				)
				failure.stack =
					"Error: lookup failed\n    at originalMessageFailure"
				auth.getSession.mockRejectedValue(failure)

				return {
					payload: {
						connection: {
							readOnly: false,
							context: {
								session: sessionExpiringAt(
									new Date(
										0,
									),
								),
							},
							webSocket: {
								close: vi.fn(),
							},
						},
						documentName: "doc1-branch1",
						requestHeaders: {},
					},
					expectedMessage:
						"beforeHandleMessage failed: lookup failed",
					expectedStack: failure.stack,
				}
			},
		},
	])(
		"logs one structured error and rejects with an empty message when $name fails",
		async ({ name, setup }, { expect }) => {
			const core = stubCore()
			const auth = stubAuth()
			const log = stubLog()
			const { payload, expectedMessage, expectedStack } =
				setup(core, auth)
			const { instance } = createHocuspocus({
				auth,
				core,
				log,
			})

			const rejection = await instance
				.hooks(name, payload as never)
				.then(
					() => undefined,
					(error: unknown) => error,
				)

			expect(rejection).toBeInstanceOf(LoggedError)
			expect(rejection).toHaveProperty("message", "")
			expect(log.error).toHaveBeenCalledTimes(1)
			expect(log.error).toHaveBeenCalledWith(
				{
					documentName: "doc1-branch1",
					stack: expectedStack,
				},
				expectedMessage,
			)
		},
	)

	it("lets one socket wait on the auth of a thousand documents", ({
		expect,
	}) => {
		const { instance } = createHocuspocus({
			auth: stubAuth(),
			core: stubCore(),
			log: stubLog(),
		})

		expect(instance.configuration.maxPendingDocuments).toBe(1_000)
	})

	// the flush is bound to the server it came with: a document the
	// server does not hold cannot have a pending store to run.
	it("flushes against its own server", async ({ expect }) => {
		const core = stubCore()
		const { flushDocument } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})
		await flushDocument("doc1-branch1")

		expect(core.storeBranchContent).toHaveBeenCalledTimes(0)
	})
	it("keeps a document whose last store failed until a retry saves it", async ({
		expect,
	}) => {
		const core = stubCore()
		core.storeBranchContent.mockRejectedValue(
			new Error("core unreachable"),
		)
		const { instance, retryFailedStores } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})

		const connection =
			await instance.openDirectConnection("doc1-branch1")
		await connection.transact((document) => {
			document.getText("icon").insert(0, "unsaved ")
		})
		await connection.disconnect()

		expect(instance.documents.has("doc1-branch1")).toBe(true)

		core.storeBranchContent.mockReset()
		core.storeBranchContent.mockResolvedValue(undefined)
		await retryFailedStores()

		expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
		expect(
			core.storeBranchContent.mock.calls[0]?.[2].icon,
		).toContain("unsaved ")

		await retryFailedStores()

		expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
	})

	it("retries a document that somebody still has open", async ({
		expect,
	}) => {
		const core = stubCore()
		core.storeBranchContent.mockRejectedValue(
			new Error("core unreachable"),
		)
		const { instance, retryFailedStores } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})

		await instance.openDirectConnection("doc1-branch1")
		const connection =
			await instance.openDirectConnection("doc1-branch1")
		await connection.disconnect()

		core.storeBranchContent.mockReset()
		core.storeBranchContent.mockResolvedValue(undefined)
		await retryFailedStores()

		expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
	})

	it("unloads a document whose store core refused", async ({
		expect,
	}) => {
		const core = stubCore()
		core.storeBranchContent.mockRejectedValue(coreFailure(403))
		const { instance, retryFailedStores } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})

		const connection =
			await instance.openDirectConnection("doc1-branch1")
		await connection.disconnect()

		expect(instance.documents.has("doc1-branch1")).toBe(false)

		core.storeBranchContent.mockClear()
		await retryFailedStores()

		expect(core.storeBranchContent).toHaveBeenCalledTimes(0)
	})

	it("unloads a document when core refuses its retry", async ({
		expect,
	}) => {
		const core = stubCore()
		core.storeBranchContent.mockRejectedValue(
			new Error("core unreachable"),
		)
		const { instance, retryFailedStores } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})

		const connection =
			await instance.openDirectConnection("doc1-branch1")
		await connection.disconnect()

		expect(instance.documents.has("doc1-branch1")).toBe(true)

		core.storeBranchContent.mockRejectedValue(coreFailure(403))
		await retryFailedStores()

		expect(instance.documents.has("doc1-branch1")).toBe(false)
	})

	it("does not retry a document whose store is still running", async ({
		expect,
	}) => {
		const core = stubCore()
		core.storeBranchContent.mockRejectedValue(
			new Error("core unreachable"),
		)
		const { instance, retryFailedStores } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})

		const connection =
			await instance.openDirectConnection("doc1-branch1")
		await connection.disconnect()

		const store = Promise.withResolvers<undefined>()
		core.storeBranchContent.mockReset()
		core.storeBranchContent.mockReturnValue(store.promise)
		const running = retryFailedStores()
		const skipped = retryFailedStores()
		store.resolve(undefined)
		await Promise.all([running, skipped])

		expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
	})

	it("stores a document whose last store failed when it is flushed", async ({
		expect,
	}) => {
		const core = stubCore()
		core.storeBranchContent.mockRejectedValue(
			new Error("core unreachable"),
		)
		const { instance, flushDocument } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})

		const connection =
			await instance.openDirectConnection("doc1-branch1")
		await connection.disconnect()
		core.storeBranchContent.mockReset()
		core.storeBranchContent.mockResolvedValue(undefined)
		await flushDocument("doc1-branch1")

		expect(core.storeBranchContent).toHaveBeenCalledTimes(1)
	})

	it.for([
		{
			name: "core is still unreachable",
			failure: new Error("core still unreachable"),
		},
		{ name: "core refuses the content", failure: coreFailure(403) },
	])(
		"rejects a flush that retries a failed store while $name",
		async ({ failure }, { expect }) => {
			const core = stubCore()
			core.storeBranchContent.mockRejectedValue(
				new Error("core unreachable"),
			)
			const { instance, flushDocument } = createHocuspocus({
				auth: stubAuth(),
				core,
				log: stubLog(),
			})

			const connection =
				await instance.openDirectConnection(
					"doc1-branch1",
				)
			await connection.disconnect()
			core.storeBranchContent.mockRejectedValue(failure)

			await expect(
				flushDocument("doc1-branch1"),
			).rejects.toBe(failure)
		},
	)

	it("shuts down while a store still fails", async ({ expect }) => {
		const core = stubCore()
		core.storeBranchContent.mockRejectedValue(
			new Error("core unreachable"),
		)
		const { instance } = createHocuspocus({
			auth: stubAuth(),
			core,
			log: stubLog(),
		})

		const connection =
			await instance.openDirectConnection("doc1-branch1")
		await connection.disconnect()
		await instance.destroy()

		expect(instance.documents.size).toBe(0)
	})

	it("resets against its own server", ({ expect }) => {
		const { resetConnections } = createHocuspocus({
			auth: stubAuth(),
			core: stubCore(),
			log: stubLog(),
		})

		expect(() => {
			resetConnections("doc1-branch1")
		}).not.toThrow()
	})

	// a handshake still running is on no document yet, so the close has to
	// reach it through the server's own hooks.
	it("refuses a handshake that was running when the user's connections were closed", async ({
		expect,
	}) => {
		let answer: (session: AuthSession) => void = () => undefined
		const auth = {
			getSession: vi.fn(
				() =>
					new Promise<AuthSession>((resolve) => {
						answer = resolve
					}),
			),
		}
		const log = stubLog()
		const { instance, closeUserConnections } = createHocuspocus({
			auth,
			core: stubCore(),
			log,
		})
		const hooks = instance.configuration as unknown as ReturnType<
			typeof createDocumentHooks
		>
		const pending = hooks.onAuthenticate({
			connectionConfig: { readOnly: false },
			documentName: "doc1-branch1",
			request: {},
			requestHeaders: { cookie: "auth.session=abc" },
			requestParameters: currentClient(),
			token: "",
		})
		closeUserConnections("user-1")
		answer(SESSION)
		const context = await pending
		const connection = {
			readOnly: false,
			webSocket: { close: vi.fn() },
		}

		await expect(
			hooks.beforeHandleMessage({ connection, context }),
		).rejects.toBeInstanceOf(LoggedError)
		expect.soft(log.error).toHaveBeenCalledWith(
			expect.anything(),
			"beforeHandleMessage failed: connections closed during the handshake",
		)
		expect.soft(connection.readOnly).toBe(true)
		expect.soft(connection.webSocket.close.mock.calls).toEqual([
			[4205, "Reset Connection"],
		])
	})

	it("refuses a handshake that was running when the document's connections were closed", async ({
		expect,
	}) => {
		let answer: (session: AuthSession) => void = () => undefined
		const auth = {
			getSession: vi.fn(
				() =>
					new Promise<AuthSession>((resolve) => {
						answer = resolve
					}),
			),
		}
		const log = stubLog()
		const { instance, closeDocumentConnections } = createHocuspocus(
			{
				auth,
				core: stubCore(),
				log,
			},
		)
		const hooks = instance.configuration as unknown as ReturnType<
			typeof createDocumentHooks
		>
		const pending = hooks.onAuthenticate({
			connectionConfig: { readOnly: false },
			documentName: "doc1-branch1",
			request: {},
			requestHeaders: { cookie: "auth.session=abc" },
			requestParameters: currentClient(),
			token: "",
		})
		closeDocumentConnections("doc1")
		answer(SESSION)
		const context = await pending
		const connection = {
			readOnly: false,
			webSocket: { close: vi.fn() },
		}

		await expect(
			hooks.beforeHandleMessage({ connection, context }),
		).rejects.toBeInstanceOf(LoggedError)
		expect.soft(log.error).toHaveBeenCalledWith(
			expect.anything(),
			"beforeHandleMessage failed: connections closed during the handshake",
		)
		expect.soft(connection.readOnly).toBe(true)
		expect.soft(connection.webSocket.close.mock.calls).toEqual([
			[4205, "Reset Connection"],
		])
	})

	it("refuses a handshake that was running when the branch's connections were reset", async ({
		expect,
	}) => {
		let answer: (session: AuthSession) => void = () => undefined
		const auth = {
			getSession: vi.fn(
				() =>
					new Promise<AuthSession>((resolve) => {
						answer = resolve
					}),
			),
		}
		const log = stubLog()
		const { instance, resetConnections } = createHocuspocus({
			auth,
			core: stubCore(),
			log,
		})
		const hooks = instance.configuration as unknown as ReturnType<
			typeof createDocumentHooks
		>
		const pending = hooks.onAuthenticate({
			connectionConfig: { readOnly: false },
			documentName: "doc1-branch1",
			request: {},
			requestHeaders: { cookie: "auth.session=abc" },
			requestParameters: currentClient(),
			token: "",
		})
		resetConnections("doc1-branch1")
		answer(SESSION)
		const context = await pending
		const connection = {
			readOnly: false,
			webSocket: { close: vi.fn() },
		}

		await expect(
			hooks.beforeHandleMessage({ connection, context }),
		).rejects.toBeInstanceOf(LoggedError)
		expect.soft(log.error).toHaveBeenCalledWith(
			expect.anything(),
			"beforeHandleMessage failed: connections closed during the handshake",
		)
		expect.soft(connection.readOnly).toBe(true)
		expect.soft(connection.webSocket.close.mock.calls).toEqual([
			[4205, "Reset Connection"],
		])
	})

	it("keeps an editor on another branch when a branch's connections are reset", async ({
		expect,
	}) => {
		const { instance, resetConnections } = createHocuspocus({
			auth: stubAuth(),
			core: stubCore(),
			log: stubLog(),
		})
		const hooks = instance.configuration as unknown as ReturnType<
			typeof createDocumentHooks
		>
		const context = await hooks.onAuthenticate({
			connectionConfig: { readOnly: false },
			documentName: "doc1-branch2",
			request: {},
			requestHeaders: { cookie: "auth.session=abc" },
			requestParameters: currentClient(),
			token: "",
		})
		const connection = {
			readOnly: false,
			webSocket: { close: vi.fn() },
		}
		resetConnections("doc1-branch1")

		await expect(
			hooks.beforeHandleMessage({ connection, context }),
		).resolves.toBeUndefined()
		expect.soft(connection.readOnly).toBe(false)
		expect.soft(connection.webSocket.close).not.toHaveBeenCalled()
	})

	it("closes document connections against its own server", ({
		expect,
	}) => {
		const { closeDocumentConnections } = createHocuspocus({
			auth: stubAuth(),
			core: stubCore(),
			log: stubLog(),
		})

		expect(() => {
			closeDocumentConnections("doc1")
		}).not.toThrow()
	})

	it("closes user connections against its own server", ({ expect }) => {
		const { closeUserConnections } = createHocuspocus({
			auth: stubAuth(),
			core: stubCore(),
			log: stubLog(),
		})

		expect(() => {
			closeUserConnections("user-1")
		}).not.toThrow()
	})
})

// applyRemote makes the change on a copy of the document and applies it
// back as one remote update under a fresh origin, the way Hocuspocus
// applies a message. It returns that origin.
function applyRemote(doc: Y.Doc, change: (client: Y.Doc) => void): object {
	const client = new Y.Doc()
	Y.applyUpdate(client, Y.encodeStateAsUpdate(doc))

	const known = Y.encodeStateVector(doc)
	client.transact(() => {
		change(client)
	})

	const origin = { source: "connection" }
	Y.applyUpdate(doc, Y.encodeStateAsUpdate(client, known), origin)

	return origin
}

// contentText is the text of the document's first paragraph.
function contentText(doc: Y.Doc): Y.XmlText {
	return (doc.getXmlFragment("content").get(0) as Y.XmlElement).get(
		0,
	) as Y.XmlText
}

// titleText is the text of the document's title.
function titleText(doc: Y.Doc): Y.XmlText {
	return (doc.getXmlFragment("name").get(0) as Y.XmlElement).get(
		0,
	) as Y.XmlText
}
