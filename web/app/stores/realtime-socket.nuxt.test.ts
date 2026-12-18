import { createPinia } from "pinia"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { useRealtimeSocketStore } from "./realtime-socket"

const URL = "ws://realtime.test/hocuspocus?schemaVersion=1"

// the real socket dials the realtime service as soon as it is built; the
// stand-in records the address it was given, the documents attached to it,
// how often its connection was closed and whether it was destroyed
vi.mock("@hocuspocus/provider", () => {
	function FakeSocket(options: { url: string }) {
		const socket = {
			url: options.url,
			configuration: { providerMap: new Map<string, object>() },
			webSocket: {
				closed: 0,
				close: () => {
					socket.webSocket.closed += 1
				},
			},
			destroyed: false,
			destroy: () => {
				socket.destroyed = true
			},
		}

		return socket
	}

	return { HocuspocusProviderWebsocket: FakeSocket }
})

describe("useRealtimeSocketStore", () => {
	describe("socketFor", () => {
		it("opens a socket to the given address", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const socket = store.socketFor(URL, "session-1")

			expect(socket.url).toBe(URL)
		})

		it("hands back the same socket within one session", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const first = store.socketFor(URL, "session-1")
			const second = store.socketFor(URL, "session-1")

			expect(second).toBe(first)
			expect(fake(first).webSocket.closed).toBe(0)
			expect(fake(first).destroyed).toBe(false)
		})

		it("reconnects the same socket for a new session", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const first = store.socketFor(URL, "session-1")
			const second = store.socketFor(URL, "session-2")

			expect(second).toBe(first)
			expect(fake(first).webSocket.closed).toBe(1)
			expect(fake(first).destroyed).toBe(false)
		})

		it("keeps the connection when the session id is missing", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const first = store.socketFor(URL, "session-1")
			const second = store.socketFor(URL, "")

			expect(second).toBe(first)
			expect(fake(first).webSocket.closed).toBe(0)
		})
	})

	describe("reconnect", () => {
		it("closes the connection and keeps the socket", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const socket = store.socketFor(URL, "session-1")
			store.reconnect("session-1")

			expect(fake(socket).webSocket.closed).toBe(1)
			expect(fake(socket).destroyed).toBe(false)
		})

		it("takes the session the new connection opens under", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const socket = store.socketFor(URL, "session-1")
			store.reconnect("session-2")
			store.socketFor(URL, "session-2")

			expect(fake(socket).webSocket.closed).toBe(1)
		})

		it("keeps its session when the session id is missing", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const socket = store.socketFor(URL, "session-1")
			store.reconnect("")
			store.socketFor(URL, "session-1")

			expect(fake(socket).webSocket.closed).toBe(1)
		})

		it("does nothing before a socket is open", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			store.reconnect("session-1")

			expect(store.socketFor(URL, "session-1")).toBeDefined()
		})
	})

	describe("release", { concurrent: false }, () => {
		beforeEach(() => {
			vi.useFakeTimers()
		})

		afterEach(() => {
			vi.useRealTimers()
		})

		it("closes the socket after ten unused seconds", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const first = store.socketFor(URL, "session-1")
			store.release()
			vi.advanceTimersByTime(10_000)

			expect(fake(first).destroyed).toBe(true)
			expect(store.socketFor(URL, "session-1")).not.toBe(first)
		})

		it("keeps the socket open until ten unused seconds pass", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const socket = store.socketFor(URL, "session-1")
			store.release()
			vi.advanceTimersByTime(9_999)

			expect(fake(socket).destroyed).toBe(false)
		})

		it("keeps the socket when a document asks for it in time", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const first = store.socketFor(URL, "session-1")
			store.release()
			vi.advanceTimersByTime(5_000)

			const second = store.socketFor(URL, "session-1")
			vi.advanceTimersByTime(10_000)

			expect(second).toBe(first)
			expect(fake(first).destroyed).toBe(false)
		})

		it("keeps the socket while a document is still on it", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			const socket = store.socketFor(URL, "session-1")
			fake(socket).configuration.providerMap.set("doc-branch", {})
			store.release()
			vi.advanceTimersByTime(10_000)

			expect(fake(socket).destroyed).toBe(false)
		})

		it("does nothing before a socket is open", ({ expect }) => {
			const store = useRealtimeSocketStore(createPinia())
			store.release()

			expect(vi.getTimerCount()).toBe(0)
		})
	})
})

interface FakeSocket {
	configuration: { providerMap: Map<string, object> }
	webSocket: { closed: number }
	destroyed: boolean
}

function fake(socket: object): FakeSocket {
	return socket as FakeSocket
}
