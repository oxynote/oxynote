import * as Sentry from "@sentry/node"
import * as Y from "yjs"
import { nanoid } from "nanoid"
import { Hocuspocus } from "@hocuspocus/server"
import { Logger } from "@hocuspocus/extension-logger"
import { isAxiosError } from "axios"
// aliased because the extension above already claims the name Logger.
import { LoggedError, type Logger as ServiceLogger } from "./logging.js"
import type { CoreClient, Editor } from "./core.js"
import { toAxiosHeaders, toHeaders } from "./headers.js"
import { bestEffort, reported } from "./reporting.js"
import { classifyChange, type Change } from "./transactions.js"
import { EDITOR_SCHEMA_VERSION } from "@oxynote/common/schema-version"
import {
	isSystemContext,
	replaceYdocContent,
	transformer,
} from "./ydocument.js"

export interface AuthSession {
	user: { id: string }
	session: { activeOrganizationId?: string | null; expiresAt: Date }
}

// the one thing the document hooks ask of better-auth. Narrowing it here
// keeps the hooks drivable from a test with a two-line stub instead of a
// configured auth instance.
export interface SessionResolver {
	getSession(input: {
		headers: Headers
		query?: { disableRefresh: boolean }
	}): Promise<AuthSession | null>
}

export interface DocumentHookDeps {
	auth: SessionResolver
	core: CoreClient
	log: ServiceLogger
}

// hocuspocus's Document adds the stateless broadcast the store hook uses
// to tell connected editors that a persist failed.
interface ConnectedDocument extends Y.Doc {
	broadcastStateless(payload: string): void
}

// the part of the hocuspocus server a flush reaches into: which documents
// are open, and the debouncer that holds their pending stores.
interface FlushableServer {
	documents: { get(documentName: string): unknown }
	debouncer: {
		isDebounced(id: string): boolean
		isCurrentlyExecuting(id: string): boolean
		executeNow(id: string): unknown
	}
}

// a client connection: the session onAuthenticate put on its context,
// and the socket behind it. A direct connection has no session.
interface ClientConnection {
	readOnly: boolean
	context: ConnectionContext | null | undefined
	webSocket: {
		close(code?: number, reason?: string): void
	}
}

// the part a reset reaches into: every open document and its client
// connections.
interface ResettableServer {
	documents: Map<string, { connections: Map<ClientConnection, unknown> }>
}

// a connection's context. onAuthenticate gives a client the session, its
// document and the number of sweeps that had run when its handshake
// started. Core's direct connections carry the other fields.
interface ConnectionContext {
	session?: AuthSession | null
	documentId?: string
	documentName?: string
	sweeps?: number
	system?: boolean
	userId?: string
	actor?: {
		kind: string
		clientId: string | null
	}
}

// what hocuspocus hands a hook that runs for one connection.
interface ConnectionPayload {
	connection: Pick<ClientConnection, "readOnly" | "webSocket"> & {
		context?: ConnectionContext | null
	}
	context?: ConnectionContext | null
}

// the close code hocuspocus itself uses when it resets a connection.
const resetConnection = { code: 4205, reason: "Reset Connection" }

// dropConnection drops a client's socket, so it reconnects and
// authenticates again. Hocuspocus's own closeConnections only tells the
// provider the document is closed, and the provider leaves it closed: it
// reopens a document after losing its socket, not after that message.
//
// the connection turns read-only first. It stays on the document until
// its socket reports the close, and until then hocuspocus still applies
// its updates.
function dropConnection(
	connection: Pick<ClientConnection, "readOnly" | "webSocket">,
): void {
	connection.readOnly = true
	connection.webSocket.close(resetConnection.code, resetConnection.reason)
}

// resetConnections drops the socket of every client on a document. Direct
// connections have no socket and are unaffected.
export function resetConnections(
	server: ResettableServer,
	documentName: string,
): void {
	const document = server.documents.get(documentName)
	if (!document) {
		return
	}

	for (const [connection] of document.connections) {
		dropConnection(connection)
	}
}

// closeDocumentConnections drops every socket on every open branch of a
// document, so a new access rule applies at once.
export function closeDocumentConnections(
	server: ResettableServer,
	documentId: string,
): void {
	for (const [name, document] of server.documents) {
		if (parseDocumentName(name).documentId !== documentId) {
			continue
		}

		for (const [connection] of document.connections) {
			dropConnection(connection)
		}
	}
}

// closeUserConnections drops every socket the user holds, on every open
// document, so a new role applies at once.
export function closeUserConnections(
	server: ResettableServer,
	userId: string,
): void {
	for (const document of server.documents.values()) {
		for (const [connection] of document.connections) {
			if (connection.context?.session?.user.id === userId) {
				dropConnection(connection)
			}
		}
	}
}

// parseDocumentName splits a document name of the form
// "documentId-branchIdentifier" into its component parts. The split is on
// the first dash: xids carry none, but a branch identifier may.
export function parseDocumentName(documentName: string): {
	documentId: string
	branchIdentifier: string
} {
	const idx = documentName.indexOf("-")

	return {
		documentId: documentName.slice(0, idx),
		branchIdentifier: documentName.slice(idx + 1),
	}
}

// DocumentGoneError means core lists no branches for the document. Every
// document has at least one, so the document was deleted.
class DocumentGoneError extends Error {}

// resolveBranchId resolves a branchIdentifier to a concrete branch ID.
// When the identifier is "default", it fetches the document's branches and
// returns the one flagged as the default.
export async function resolveBranchId(
	core: CoreClient,
	documentId: string,
	branchIdentifier: string,
): Promise<string> {
	if (branchIdentifier !== "default") {
		return branchIdentifier
	}

	const branches = await core.fetchBranches(documentId)
	if (branches.length === 0) {
		throw new DocumentGoneError(
			`document ${documentId} has no branches`,
		)
	}

	const defaultBranch = branches.find((b) => b.default)
	if (!defaultBranch) {
		throw new Error(
			`no default branch found for document ${documentId}`,
		)
	}

	return defaultBranch.branchId
}

// branchIsProtected reports whether the branch takes writes from a person
// at all. A branch that does not is read-only on the wire: keeping an edit
// out of the document is the only way to keep it out of the whole-document
// state a later persist carries, whoever that persist belongs to. A
// branch core does not list was deleted, so it takes no writes either. Its
// document may still be open, but no store can keep an edit to it.
async function branchIsProtected(
	core: CoreClient,
	documentId: string,
	branchIdentifier: string,
): Promise<boolean> {
	const branches = await core.fetchBranches(documentId)
	const branch = branches.find((b) =>
		branchIdentifier === "default"
			? b.default
			: b.branchId === branchIdentifier,
	)

	return branch?.protected ?? true
}

// knowsEditorSchema reports whether the client connected with an editor
// schema at least as new as this server's. y-prosemirror deletes every
// node its schema does not know, and that delete syncs to everyone.
function knowsEditorSchema(requestParameters: URLSearchParams): boolean {
	const version = Number(requestParameters.get("schemaVersion"))

	return Number.isInteger(version) && version >= EDITOR_SCHEMA_VERSION
}

// the placeholder a branch gets when core has content for it that is not a
// prosemirror document — a branch that has never been written to.
function defaultDocumentContent() {
	return {
		type: "doc",
		content: [
			{
				type: "paragraph",
				attrs: { uid: nanoid() },
				content: [
					{ type: "text", text: "Hello World!" },
				],
			},
		],
	}
}

// core stores whatever the last persist wrote. Content that is not a
// prosemirror document belongs to a branch nobody has written to yet, and
// gets the placeholder — but a branch with no content at all is a broken
// row, and failing the load is what surfaces that. Seeding an empty
// document instead would persist over whatever the row should have held.
function seedContent(
	content: unknown,
	documentId: string,
	branchId: string,
): unknown {
	if (content === null || content === undefined) {
		throw new Error(
			`document ${documentId} branch ${branchId} has no stored content`,
		)
	}

	if (
		typeof content === "object" &&
		(content as { type?: unknown }).type === "doc"
	) {
		return content
	}

	return defaultDocumentContent()
}

function documentTitle(doc: Y.Doc): string {
	const name = transformer.fromYdoc(doc, "name") as {
		content?: { content?: { text?: string }[] }[]
	}

	return name.content?.[0]?.content?.[0]?.text || "Untitled Document"
}

function encodeState(doc: Y.Doc): string {
	return Buffer.from(Y.encodeStateAsUpdate(doc)).toString("base64")
}

function withLoggedHookErrors<
	T extends Record<string, (...args: never[]) => unknown>,
>(hooks: T, log: ServiceLogger): T {
	const wrapped: Record<string, (...args: never[]) => unknown> = {}

	for (const [name, fn] of Object.entries(hooks)) {
		wrapped[name] = async (...args: never[]) => {
			try {
				return await fn(...args)
			} catch (err) {
				const payload: unknown = args[0]
				const message =
					err instanceof Error
						? err.message
						: String(err)
				const stack =
					err instanceof Error
						? err.stack
						: String(err)

				log.error(
					{
						documentName: (
							payload as {
								documentName: string
							}
						).documentName,
						stack,
					},
					`${name} failed: ${message}`,
				)
				// hocuspocus prints what a hook throws, and axios errors
				// carry the cookie.
				throw new LoggedError()
			}
		}
	}

	return wrapped as T
}

export function createDocumentHooks({ auth, core }: DocumentHookDeps) {
	// who changed the content, title or icon of each open document since
	// its last persist. Held per hooks instance so nothing carries over between servers — or, in a
	// test, between cases.
	const documentAuthors = new Map<string, Set<string>>()

	// who edited each open document since its last persist, with what
	// they edited through. One person's edits through two clients stay
	// apart, so each is credited on its own.
	const documentEditors = new Map<string, Map<string, Editor>>()

	// who changed each open document's title since its last persist,
	// the newest of them.
	const documentRenamers = new Map<string, Editor>()

	// who changed each open document's icon since its last persist, the
	// newest of them.
	const documentIconChangers = new Map<string, Editor>()

	// what each change to an open document touched, by the origin it
	// arrived under. Hocuspocus gives every message it applies and every
	// direct transaction an origin of its own, and hands it back to
	// onChange.
	const changesByOrigin = new WeakMap<object, Change>()

	// whether every change to each open document since its last persist
	// came from core. A document nobody has changed is absent, and a
	// persist of one reads as an ordinary write: core's permission is
	// only ever lent to changes seen arriving under it.
	const documentSystemOnly = new Map<string, boolean>()

	// the most recent persist of each document, settled or not. A flush
	// awaits the one it triggered or found in flight, which is how a
	// failure onStoreDocument swallows for the editors' sake still
	// reaches the caller that needed the content stored.
	const lastPersist = new Map<string, Promise<void>>()

	// the open documents whose last persist failed in a way that a later
	// one may not. Core refusing the content is not one of them.
	const unsavedDocuments = new Set<string>()

	// a close only reaches a connection that is already on its document.
	// A handshake still running is not, and it would attach with the
	// session and role it read before the sweep. So the sweeps of each
	// user, each document and each branch are counted, and each
	// connection remembers the count its handshake started at.
	let sweeps = 0
	const lastUserSweep = new Map<string, number>()
	const lastDocumentSweep = new Map<string, number>()
	const lastBranchSweep = new Map<string, number>()

	function sweptSinceHandshake(
		context: ConnectionContext | null | undefined,
	): boolean {
		const userId = context?.session?.user.id
		if (userId === undefined || context?.sweeps === undefined) {
			return false
		}

		const documentSweep =
			context.documentId === undefined
				? 0
				: (lastDocumentSweep.get(context.documentId) ??
					0)

		const branchSweep =
			context.documentName === undefined
				? 0
				: (lastBranchSweep.get(context.documentName) ??
					0)

		return (
			Math.max(
				lastUserSweep.get(userId) ?? 0,
				documentSweep,
				branchSweep,
			) > context.sweeps
		)
	}

	// restoreWindow puts back what a failed persist drained, together with
	// what changed since. The newest author, renamer and icon changer win,
	// and one user's edit keeps the next persist an ordinary write.
	function restoreWindow(
		documentName: string,
		failed: {
			authors: string[]
			editors: Map<string, Editor>
			renamer: Editor | null
			iconChanger: Editor | null
			systemOnly: boolean | undefined
		},
	): void {
		const authors = documentAuthors.get(documentName) ?? new Set()
		documentAuthors.set(
			documentName,
			new Set([
				...failed.authors.filter(
					(id) => !authors.has(id),
				),
				...authors,
			]),
		)

		documentEditors.set(
			documentName,
			new Map([
				...failed.editors,
				...(documentEditors.get(documentName) ?? []),
			]),
		)

		if (failed.renamer && !documentRenamers.has(documentName)) {
			documentRenamers.set(documentName, failed.renamer)
		}

		if (
			failed.iconChanger &&
			!documentIconChangers.has(documentName)
		) {
			documentIconChangers.set(
				documentName,
				failed.iconChanger,
			)
		}

		if (failed.systemOnly !== undefined) {
			documentSystemOnly.set(
				documentName,
				failed.systemOnly &&
					(documentSystemOnly.get(documentName) ??
						true),
			)
		}
	}

	return {
		unsavedDocuments,

		recordUserSweep: (userId: string): void => {
			sweeps += 1
			lastUserSweep.set(userId, sweeps)
		},

		recordDocumentSweep: (documentId: string): void => {
			sweeps += 1
			lastDocumentSweep.set(documentId, sweeps)
		},

		recordBranchSweep: (documentName: string): void => {
			sweeps += 1
			lastBranchSweep.set(documentName, sweeps)
		},

		async onAuthenticate({
			connectionConfig,
			documentName,
			request,
			requestHeaders,
			requestParameters,
			token,
		}: {
			connectionConfig: { readOnly: boolean }
			documentName: string
			request: any
			requestHeaders: any
			requestParameters: URLSearchParams
			token: string
		}) {
			const { documentId, branchIdentifier } =
				parseDocumentName(documentName)

			// read before the session, so a sweep that lands while
			// the session is being read counts too.
			const sweepsAtStart = sweeps

			const session = await auth.getSession({
				headers: toHeaders(request, requestHeaders),
			})
			if (!session || token === "force-error") {
				throw new Error("not authenticated")
			}

			// core decides the user's role on this document. The
			// caller's own headers are forwarded, so core rejects a
			// document the user cannot see. Only an editor or an admin
			// writes, so a role core adds later only reads.
			const role = await reported(async () => {
				try {
					return await core.fetchDocumentRole(
						documentId,
						{
							headers: toAxiosHeaders(
								requestHeaders,
							),
						},
					)
				} catch (err) {
					// core answers 403 or 404 for a
					// document the user may not open.
					// That refusal is expected, so it is
					// not reported.
					if (
						isAxiosError(err) &&
						(err.response?.status === 403 ||
							err.response?.status ===
								404)
					) {
						return null
					}

					throw err
				}
			})
			if (role === null) {
				throw new Error("not authenticated")
			}

			connectionConfig.readOnly =
				!(role === "editor" || role === "admin") ||
				!knowsEditorSchema(requestParameters) ||
				(await reported(() =>
					branchIsProtected(
						core,
						documentId,
						branchIdentifier,
					),
				))

			return {
				session,
				documentId,
				documentName,
				sweeps: sweepsAtStart,
			}
		},

		// hocuspocus calls this once the connection is on its document.
		// A connection that sends nothing never reaches
		// beforeHandleMessage, but it would still receive every update.
		connected({ connection, context }: ConnectionPayload) {
			if (sweptSinceHandshake(context)) {
				dropConnection(connection)
			}

			return Promise.resolve()
		},

		// idle connections are checked only when they send a message.
		async beforeHandleMessage({
			connection,
			context,
			requestHeaders,
		}: ConnectionPayload & { requestHeaders?: unknown }) {
			const ctx = context ?? connection.context
			if (sweptSinceHandshake(ctx)) {
				dropConnection(connection)
				throw new Error(
					"connections closed during the handshake",
				)
			}

			// direct connections from core have no session and are
			// already trusted.
			const expiresAt = ctx?.session?.session.expiresAt
			if (
				!ctx?.session ||
				(expiresAt && Date.now() < expiresAt.getTime())
			) {
				return
			}

			let session: AuthSession | null

			try {
				session = await reported(() =>
					auth.getSession({
						headers: toHeaders(
							undefined,
							requestHeaders,
						),
						query: { disableRefresh: true },
					}),
				)
			} catch (err) {
				dropConnection(connection)
				throw err
			}

			if (sweptSinceHandshake(ctx)) {
				dropConnection(connection)
				throw new Error(
					"connections closed during the handshake",
				)
			}

			if (
				!session ||
				session.session.expiresAt.getTime() <=
					Date.now()
			) {
				dropConnection(connection)
				throw new Error("not authenticated")
			}

			ctx.session = session
		},

		afterLoadDocument({ document }: { document: Y.Doc }) {
			document.on("afterTransaction", (tr: Y.Transaction) => {
				const origin: unknown = tr.origin

				// yjs tidies formatting in transactions of its own,
				// which have no origin.
				if (
					typeof origin === "object" &&
					origin !== null
				) {
					changesByOrigin.set(
						origin,
						classifyChange(tr),
					)
				}
			})

			return Promise.resolve()
		},

		onChange({
			context,
			documentName,
			transactionOrigin,
		}: {
			context?: ConnectionContext | null
			documentName: string
			transactionOrigin?: unknown
		}) {
			documentSystemOnly.set(
				documentName,
				(documentSystemOnly.get(documentName) ??
					true) &&
					isSystemContext(context),
			)

			const userId =
				context?.session?.user.id ?? context?.userId
			if (!userId) {
				return Promise.resolve()
			}

			// a change the listener did not see counts as an edit of
			// the content. A change to comments alone makes nobody an
			// author or an editor.
			const change = changesByOrigin.get(
				transactionOrigin as object,
			) ?? {
				content: true,
				title: false,
				icon: false,
			}
			if (!change.content && !change.title && !change.icon) {
				return Promise.resolve()
			}

			let set = documentAuthors.get(documentName)
			if (!set) {
				set = new Set()
				documentAuthors.set(documentName, set)
			}

			// core records the last author as the one who last updated
			// the document, so the latest author moves to the end.
			set.delete(userId)
			set.add(userId)

			// a socket edit is the user's own. Only a batch core sends
			// for an agent carries an actor.
			const actor = context?.session
				? undefined
				: context?.actor
			const editor: Editor = {
				userId,
				kind: actor?.kind ?? "user",
				clientId: actor?.clientId ?? null,
			}

			let editors = documentEditors.get(documentName)
			if (!editors) {
				editors = new Map()
				documentEditors.set(documentName, editors)
			}

			if (change.content) {
				editors.set(
					`${editor.kind}:${userId}:${editor.clientId ?? ""}`,
					editor,
				)
			}

			if (change.title) {
				documentRenamers.set(documentName, editor)
			}

			if (change.icon) {
				documentIconChangers.set(documentName, editor)
			}

			return Promise.resolve()
		},

		onLoadDocument({
			documentName,
		}: {
			documentName: string
		}): Promise<Y.Doc> {
			return reported(async () => {
				const { documentId, branchIdentifier } =
					parseDocumentName(documentName)
				const branchId = await resolveBranchId(
					core,
					documentId,
					branchIdentifier,
				)

				const branch = await core.fetchBranchContent(
					documentId,
					branchId,
				)

				if (branch.rawContent) {
					const ydoc = new Y.Doc()

					Y.applyUpdate(
						ydoc,
						new Uint8Array(
							Buffer.from(
								branch.rawContent,
								"base64",
							),
						),
					)

					return ydoc
				}

				const ydoc = new Y.Doc()

				replaceYdocContent(ydoc, {
					name: branch.documentName,
					content: seedContent(
						branch.content,
						documentId,
						branchId,
					),
					icon: branch.icon,
				})

				// persist rawContent immediately to prevent
				// content duplication. Without this, if the
				// server restarts before onStoreDocument runs,
				// onLoadDocument would create a new Y.Doc with a
				// different clientID, causing the reconnecting
				// client's existing state to merge with the new
				// state instead of being recognized as identical
				// — duplicating all content.
				await bestEffort(() =>
					core.storeBranchContent(
						documentId,
						branchId,
						{
							name: branch.documentName,
							icon: branch.icon,
							content: branch.content,
							authors: [],
							editors: [],
							renamer: null,
							iconChanger: null,
							rawContent: encodeState(
								ydoc,
							),
							system: true,
						},
					),
				)

				return ydoc
			})
		},

		async onStoreDocument(data: {
			documentName: string
			document: ConnectedDocument
			lastContext?: ConnectionContext | null
		}) {
			// each map below describes the window this persist
			// closes, so it is drained before anything that can
			// fail: a throw on the way to core must not leave one
			// window's answer standing for the next.
			const authors = Array.from(
				documentAuthors.get(data.documentName) ?? [],
			)
			documentAuthors.delete(data.documentName)

			const editors =
				documentEditors.get(data.documentName) ??
				new Map<string, Editor>()
			documentEditors.delete(data.documentName)

			const renamer =
				documentRenamers.get(data.documentName) ?? null
			documentRenamers.delete(data.documentName)

			const iconChanger =
				documentIconChangers.get(data.documentName) ??
				null
			documentIconChangers.delete(data.documentName)

			// nothing but core changed the document, so the persist
			// carries core's own permission and a protected branch
			// accepts it. One edit in the window is enough to make
			// it an ordinary write. A window with no change at all,
			// such as a core batch whose operations all failed, takes
			// the permission of the connection that stores it.
			const systemOnly = documentSystemOnly.get(
				data.documentName,
			)
			const system =
				systemOnly ?? isSystemContext(data.lastContext)

			documentSystemOnly.delete(data.documentName)

			const persist = (async () => {
				// the document is read before the first await, in the
				// step that drained the maps above. A change that lands
				// while the branch resolves goes to the next persist,
				// together with who made it.
				const update = {
					name: documentTitle(data.document),
					icon: data.document
						.getText("icon")
						.toJSON(),
					content: transformer.fromYdoc(
						data.document,
						"content",
					) as unknown,
					authors,
					editors: Array.from(editors.values()),
					renamer,
					iconChanger,
					rawContent: encodeState(data.document),
					system,
				}

				const { documentId, branchIdentifier } =
					parseDocumentName(data.documentName)
				const branchId = await resolveBranchId(
					core,
					documentId,
					branchIdentifier,
				)

				await core.storeBranchContent(
					documentId,
					branchId,
					update,
				)
			})()

			lastPersist.set(data.documentName, persist)

			try {
				await persist
				unsavedDocuments.delete(data.documentName)
			} catch (err) {
				const status = isAxiosError(err)
					? err.response?.status
					: undefined

				// core answers 404 once the branch is gone, and lists no
				// branches once the document is gone. Either way nothing
				// can store it again, so the store stops without an
				// error. Then hocuspocus unloads the document instead of
				// keeping it for a client that reconnects.
				if (
					err instanceof DocumentGoneError ||
					status === 404
				) {
					unsavedDocuments.delete(
						data.documentName,
					)
					return
				}

				// a retry that fails again is not reported again.
				if (!unsavedDocuments.has(data.documentName)) {
					Sentry.captureException(err)
				}

				if (
					status !== undefined &&
					status >= 400 &&
					status < 500
				) {
					unsavedDocuments.delete(
						data.documentName,
					)
				} else {
					unsavedDocuments.add(data.documentName)

					// the next persist carries these changes too.
					restoreWindow(data.documentName, {
						authors,
						editors,
						renamer,
						iconChanger,
						systemOnly,
					})
				}

				data.document.broadcastStateless(
					JSON.stringify({
						type: "error",
						code: "hocuspocus.store_failed",
					}),
				)

				// hocuspocus keeps a document whose store threw in memory.
				throw err
			}
		},

		// flushDocument runs the document's pending store now and resolves
		// once core has it, or rejects with what the store failed on. A
		// document that is not open, or has nothing pending, is left
		// alone. One whose last store failed is stored again, so an old
		// failure cannot block a later caller.
		flushDocument: async (
			server: FlushableServer,
			documentName: string,
			retryFailedStore: (
				documentName: string,
			) => Promise<void>,
		): Promise<void> => {
			if (!server.documents.get(documentName)) {
				return
			}

			const id = `onStoreDocument-${documentName}`

			if (server.debouncer.isDebounced(id)) {
				// runs onStoreDocument under the document's save
				// mutex, after any persist already in flight.
				await server.debouncer.executeNow(id)
			} else if (!server.debouncer.isCurrentlyExecuting(id)) {
				if (!unsavedDocuments.has(documentName)) {
					return
				}

				await retryFailedStore(documentName)
			}

			await lastPersist.get(documentName)
		},
	}
}

interface HocuspocusServer {
	instance: Hocuspocus
	flushDocument: (documentName: string) => Promise<void>
	retryFailedStores: () => Promise<void>
	resetConnections: (documentName: string) => void
	closeDocumentConnections: (documentId: string) => void
	closeUserConnections: (userId: string) => void
}

export function createHocuspocus(deps: DocumentHookDeps): HocuspocusServer {
	const { log } = deps
	const {
		flushDocument,
		unsavedDocuments,
		recordUserSweep,
		recordDocumentSweep,
		recordBranchSweep,
		...hooks
	} = createDocumentHooks(deps)

	const instance = new Hocuspocus<ConnectionContext>({
		// a line per connection, load, change and persist: a traffic
		// trace, so DEBUG.
		extensions: [
			new Logger({
				log: (...args: unknown[]) => {
					log.debug(
						args
							.map((arg) =>
								String(arg),
							)
							.join(" "),
					)
				},
			}),
		],
		// the editor syncs every branch of a document over one socket. The
		// default of 100 documents waiting for auth would close the socket
		// on a document with more branches, and the reconnect would fail
		// the same way.
		maxPendingDocuments: 1_000,
		...withLoggedHookErrors(hooks, log),
		// hocuspocus unloads a document when its last client leaves, even
		// if its last store failed. Throwing here keeps it for a retry. On
		// shutdown nothing would retry it, so it may unload.
		beforeUnloadDocument: ({ instance, documentName }) =>
			unsavedDocuments.has(documentName) &&
			!instance.isShuttingDown
				? Promise.reject(new LoggedError())
				: Promise.resolve(),
	})

	const retryFailedStore = async (documentName: string) => {
		const document = instance.documents.get(documentName)
		const payload = instance.failedStores.get(documentName)

		// a store that is still running would only make another one wait
		// behind it.
		if (
			!document ||
			!payload ||
			instance.debouncer.isCurrentlyExecuting(
				`onStoreDocument-${documentName}`,
			)
		) {
			return
		}

		await instance.storeDocumentHooks(
			document,
			{ ...payload, document },
			true,
		)

		// hocuspocus does not unload a document that core refused. This
		// keeps one that is open or unsaved.
		await instance.unloadDocument(document)
	}

	return {
		instance,
		flushDocument: (documentName) =>
			flushDocument(instance, documentName, retryFailedStore),
		// hocuspocus's own retryFailedStores skips a document that still
		// has clients, and also retries what core refused.
		retryFailedStores: async () => {
			await Promise.all(
				Array.from(unsavedDocuments, retryFailedStore),
			)
		},
		resetConnections: (documentName) => {
			recordBranchSweep(documentName)
			resetConnections(instance, documentName)
		},
		closeDocumentConnections: (documentId) => {
			recordDocumentSweep(documentId)
			closeDocumentConnections(instance, documentId)
		},
		closeUserConnections: (userId) => {
			recordUserSweep(userId)
			closeUserConnections(instance, userId)
		},
	}
}
