import { defineStore } from "pinia"
import { HocuspocusProviderWebsocket } from "@hocuspocus/provider"

// the realtime service drops a connection that carries no document, and the
// socket then reconnects for nothing. So a socket left unused closes, but
// only after a pause, because the next document opens right after a switch.
const IDLE_CLOSE_MS = 10_000

// one socket carries every document the editor syncs, so opening a document
// does not open a connection of its own. The realtime service reads the
// session from the socket's upgrade request, so a new session needs a new
// connection.
export const useRealtimeSocketStore = defineStore("realtime-socket", () => {
	let socket: HocuspocusProviderWebsocket | null = null
	let socketSessionId: string | null = null
	let idleClose: ReturnType<typeof setTimeout> | undefined

	function socketFor(
		url: string,
		sessionId: string,
	): HocuspocusProviderWebsocket {
		clearTimeout(idleClose)

		if (!socket) {
			socket = new HocuspocusProviderWebsocket({ url })
			socketSessionId = sessionId

			return socket
		}

		// a failed session read leaves the id empty. The connection stays then,
		// because its documents would fail to authenticate again.
		if (sessionId && sessionId !== socketSessionId) {
			socketSessionId = sessionId
			// closing the connection keeps the socket and its documents. It
			// reconnects with the current cookie, and every document on it
			// authenticates again.
			socket.webSocket?.close()
		}

		return socket
	}

	// reconnect opens a new connection for the documents the service
	// refused. The refusal leaves the connection open, so nothing else
	// brings them back. An empty id keeps the one the socket has.
	function reconnect(sessionId: string): void {
		if (!socket) {
			return
		}

		socketSessionId = sessionId || socketSessionId
		socket.webSocket?.close()
	}

	// release closes the socket once no document has used it for a while.
	function release(): void {
		if (!socket || socket.configuration.providerMap.size > 0) {
			return
		}

		clearTimeout(idleClose)
		idleClose = setTimeout(() => {
			socket?.destroy()
			socket = null
			socketSessionId = null
		}, IDLE_CLOSE_MS)
	}

	return { socketFor, reconnect, release }
})
