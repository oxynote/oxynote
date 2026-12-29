import {
	HocuspocusProvider,
	HocuspocusProviderWebsocket,
} from "@hocuspocus/provider"
import type { Page, WebSocketRoute } from "@playwright/test"
import WebSocket from "ws"
import { sessionCookie } from "./api"
import { REALTIME_WS_URL } from "./config"

// documentAccepted opens a hocuspocus connection for documentName as the
// page's own user and reports the verdict the realtime server answers
// with. It runs the app's own client, given the app's own arguments —
// the document name is the only thing a test chooses.
//
// The provider builds its socket from a url and nothing else, so the
// session rides in a subclass that adds the cookie header: a browser
// attaches it unasked, node does not.
export async function documentAccepted(
	page: Page,
	documentName: string,
): Promise<boolean> {
	const cookie = await sessionCookie(page)

	class SessionWebSocket extends WebSocket {
		constructor(url: string) {
			super(url, { headers: { cookie } })
		}
	}

	const socket = new HocuspocusProviderWebsocket({
		url: REALTIME_WS_URL,
		WebSocketPolyfill: SessionWebSocket,
	})

	return new Promise<boolean>((resolve) => {
		let provider: HocuspocusProvider | null = null

		const settle = (accepted: boolean): void => {
			provider?.destroy()
			socket.destroy()
			resolve(accepted)
		}

		provider = new HocuspocusProvider({
			name: documentName,
			token: "notoken",
			websocketProvider: socket,
			onAuthenticated: () => {
				settle(true)
			},
			onAuthenticationFailed: () => {
				settle(false)
			},
			// a refusal the server closes on rather than answers
			// would otherwise hang until the test budget expires
			onClose: () => {
				settle(false)
			},
		})

		// the provider only wires itself up to a socket it created
		// itself; one passed in has to be attached by hand, and without
		// this nothing ever connects
		provider.attach()
	})
}

// negotiatedExtensions opens a realtime connection through the front door
// and returns the extensions the server agreed to. It offers plain
// permessage-deflate with no window size, as Firefox does. That is the
// offer a server limit on the client's window would turn away.
export function negotiatedExtensions(): Promise<string> {
	return new Promise((resolve, reject) => {
		// ws leaves the window out of its offer when the value is 0
		const socket = new WebSocket(REALTIME_WS_URL, {
			perMessageDeflate: { clientMaxWindowBits: 0 },
		})

		socket.on("open", () => {
			resolve(socket.extensions)
			socket.close()
		})
		socket.on("error", reject)
	})
}

// RealtimeControl cuts a page's realtime connection and lets it back.
interface RealtimeControl {
	cut: () => Promise<void>
	restore: () => void
}

// controlRealtime lets a test cut the page's realtime connection, as a
// sleeping laptop would. Playwright's own offline mode leaves an open
// socket alone. It only sees sockets opened after it is called.
export async function controlRealtime(page: Page): Promise<RealtimeControl> {
	const open = new Set<{ client: WebSocketRoute; server: WebSocketRoute }>()
	let offline = false

	await page.routeWebSocket(`${REALTIME_WS_URL}**`, async (client) => {
		if (offline) {
			await client.close()

			return
		}

		open.add({ client, server: client.connectToServer() })
	})

	return {
		cut: async () => {
			offline = true

			for (const { client, server } of open) {
				await client.close()
				await server.close()
			}

			open.clear()
		},
		restore: () => {
			offline = false
		},
	}
}
