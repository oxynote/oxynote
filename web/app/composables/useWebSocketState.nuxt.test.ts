import { mockNuxtImport } from "@nuxt/test-utils/runtime"
import { beforeEach, describe, it, vi } from "vitest"
import useWebSocketState from "./useWebSocketState"

interface CapturedWsOptions {
	immediate?: boolean
	autoClose?: boolean
	autoReconnect?: {
		retries: () => boolean
		delay: (attempt: number) => number
	}
	onConnected?: (ws: unknown) => void
	onDisconnected?: () => void
	onMessage?: (ws: unknown, msg: unknown) => void
}

const { useWebSocketMock, useWebSocketStateStoreMock } = vi.hoisted(() => {
	// the default implementations keep the app bootstrap alive: the
	// websocket plugin builds this composable during nuxt init
	return {
		useWebSocketMock: vi.fn((_url: unknown, _opts: CapturedWsOptions): any => ({
			open: () => undefined,
			close: () => undefined,
		})),
		// init exists because the websocket plugin calls it during nuxt init
		useWebSocketStateStoreMock: vi.fn((): any => ({
			state: null,
			init: () => undefined,
		})),
	}
})

mockNuxtImport("useWebSocket", () => useWebSocketMock)
mockNuxtImport("useWebSocketStateStore", () => useWebSocketStateStoreMock)

function arrange(opts?: {
	authenticated?: boolean
	storeState?: object | null
}) {
	const open = vi.fn()
	const close = vi.fn()
	useWebSocketMock.mockReturnValue({ open, close })
	useWebSocketStateStoreMock.mockReturnValue({
		state: opts?.storeState ?? null,
	})

	const control = useWebSocketState({
		authenticated: opts?.authenticated ?? true,
	})

	const captured = useWebSocketMock.mock.calls[0]
	if (!control || !captured) {
		throw new Error("the composable did not create a websocket")
	}

	return { control, open, close, url: captured[0], ws: captured[1] }
}

function makeStoreState() {
	return {
		ws: null as unknown,
		resubscribeAll: vi.fn(),
		processMessage: vi.fn(),
	}
}

// the tests arrange shared module-level mocks (mockNuxtImport singletons),
// so they cannot interleave
describe("useWebSocketState", { concurrent: false }, () => {
	// restoreMocks does not touch hand-made vi.fn() singletons in vitest 4
	// — reset the module-level mocks explicitly
	beforeEach(() => {
		useWebSocketMock.mockReset()
		useWebSocketStateStoreMock.mockReset()
	})

	it("connects to the core websocket endpoint without auto-connecting", ({
		expect,
	}) => {
		const { url, ws } = arrange()

		// the core ws base is empty in the test runtime config
		expect(url).toBe("/api/ws")
		expect(ws.immediate).toBe(false)
		expect(ws.autoClose).toBe(false)
	})

	it("opens and closes the connection on demand", ({ expect }) => {
		const { control, open, close } = arrange()

		control.openConn()
		control.closeConn()

		expect(open).toHaveBeenCalledTimes(1)
		expect(close).toHaveBeenCalledTimes(1)
	})

	describe("autoReconnect", () => {
		it.for([
			{ name: "retries while authenticated", input: true, expected: true },
			{
				name: "does not retry when unauthenticated",
				input: false,
				expected: false,
			},
		])("$name", ({ input, expected }, { expect }) => {
			const { ws } = arrange({ authenticated: input })

			expect(ws.autoReconnect?.retries()).toBe(expected)
		})

		it.for([
			{ name: "the first retry", input: 1, expected: 2_500 },
			{ name: "the last quick retry", input: 30, expected: 2_500 },
			{ name: "every later retry", input: 31, expected: 30_000 },
		])("waits $expected ms before $name", ({ input, expected }, { expect }) => {
			const { ws } = arrange()

			expect(ws.autoReconnect?.delay(input)).toBe(expected)
		})
	})

	it("attaches the socket to the state store on connect", ({ expect }) => {
		const storeState = makeStoreState()
		const { ws } = arrange({ storeState })
		const socket = {}
		ws.onConnected?.(socket)

		expect(storeState.ws).toBe(socket)
		expect(storeState.resubscribeAll).toHaveBeenCalledTimes(1)
	})

	it("detaches the socket from the state store on disconnect", ({ expect }) => {
		const storeState = makeStoreState()
		storeState.ws = {}
		const { ws } = arrange({ storeState })
		ws.onDisconnected?.()

		expect(storeState.ws).toBeNull()
	})

	it("forwards messages to the state store", ({ expect }) => {
		const storeState = makeStoreState()
		const { ws } = arrange({ storeState })
		const message = { data: "{}" }
		ws.onMessage?.({}, message)

		expect(storeState.processMessage).toHaveBeenCalledExactlyOnceWith(message)
	})

	it("tolerates a missing state store on socket events", ({ expect }) => {
		const { ws } = arrange({ storeState: null })

		expect(() => {
			ws.onConnected?.({})
			ws.onDisconnected?.()
			ws.onMessage?.({}, { data: "{}" })
		}).not.toThrow()
	})
})
