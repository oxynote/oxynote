const QUICK_RETRIES = 30
const QUICK_RETRY_DELAY_MS = 2_500
const SLOW_RETRY_DELAY_MS = 30_000

export default function (opts: { authenticated: MaybeRefOrGetter<boolean> }) {
	if (!import.meta.client) {
		// NOCOV: server-only guard; tests run the client bundle.
		return undefined
	}

	const store = useWebSocketStateStore()
	const config = useRuntimeConfig()

	const wsControl = useWebSocket(`${config.public.coreAPIBaseWsURL}/api/ws`, {
		immediate: false,
		autoClose: false,
		autoReconnect: {
			retries: () => toValue(opts.authenticated),
			// a long outage is retried less often, but never given up on
			delay: (attempt) =>
				attempt <= QUICK_RETRIES ? QUICK_RETRY_DELAY_MS : SLOW_RETRY_DELAY_MS,
		},
		onConnected: (ws: WebSocket) => {
			if (store.state) {
				store.state.ws = ws
				store.state.resubscribeAll()
			}
		},
		onDisconnected: () => {
			if (store.state) {
				store.state.ws = null
			}
		},
		onMessage: (_: WebSocket, msg: MessageEvent<string>) => {
			if (store.state) {
				store.state.processMessage(msg)
			}
		},
	})

	function openConn() {
		wsControl.open()
	}

	function closeConn() {
		wsControl.close()
	}

	return {
		openConn,
		closeConn,
	}
}
