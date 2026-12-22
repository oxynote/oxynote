import { setImmediate } from "node:timers/promises"
import { beforeEach, describe, it, vi } from "vitest"
import * as Sentry from "@sentry/node"
import { bestEffort, reportCrash, reported } from "./reporting.js"
import { stubLog } from "./test-helpers.js"

vi.mock("@sentry/node", () => ({
	captureException: vi.fn(),
	close: vi.fn(),
}))

const captureException = vi.mocked(Sentry.captureException)
const close = vi.mocked(Sentry.close)

// the sentry module mock is a per-file singleton, so call-count assertions
// on it cannot be isolated across interleaving tests. vitest 4's
// restoreMocks does not reset a hand-made vi.fn(), so it is cleared here.
describe("reported", { concurrent: false }, () => {
	beforeEach(() => {
		captureException.mockClear()
	})

	it("returns what the work resolved to", async ({ expect }) => {
		expect(await reported(() => Promise.resolve("value"))).toBe(
			"value",
		)
		expect(captureException).toHaveBeenCalledTimes(0)
	})

	it("reports the failure and lets the caller see it", async ({
		expect,
	}) => {
		const failure = new Error("core unreachable")

		await expect(
			reported(() => Promise.reject(failure)),
		).rejects.toBe(failure)
		expect(captureException).toHaveBeenCalledTimes(1)
		expect(captureException).toHaveBeenCalledWith(failure)
	})

	// axios rejects with its own error shape rather than an Error, and
	// nothing here inspects the value on its way past
	it("reports a rejection that is not an Error", async ({ expect }) => {
		const rejection = { response: { status: 500 } }
		const run = vi.fn().mockRejectedValue(rejection)

		await expect(reported(run)).rejects.toBe(rejection)
		expect(captureException).toHaveBeenCalledWith(rejection)
	})

	it("reports a synchronous throw from the work itself", async ({
		expect,
	}) => {
		const failure = new Error("built the request wrong")

		await expect(
			reported(() => {
				throw failure
			}),
		).rejects.toBe(failure)
		expect(captureException).toHaveBeenCalledTimes(1)
	})
})

describe("bestEffort", { concurrent: false }, () => {
	beforeEach(() => {
		captureException.mockClear()
	})

	it("runs the effect and reports nothing when it succeeds", async ({
		expect,
	}) => {
		const effect = vi.fn().mockResolvedValue(undefined)
		await bestEffort(effect)

		expect(effect).toHaveBeenCalledTimes(1)
		expect(captureException).toHaveBeenCalledTimes(0)
	})

	// the work this effect belongs to has already succeeded, so a failure
	// here must stay visible without reaching the caller
	it("reports the failure and resolves anyway", async ({ expect }) => {
		const failure = new Error("core unreachable")

		await expect(
			bestEffort(() => Promise.reject(failure)),
		).resolves.toBeUndefined()
		expect(captureException).toHaveBeenCalledWith(failure)
	})

	it("reports a synchronous throw from the effect itself", async ({
		expect,
	}) => {
		const failure = new Error("nothing to disconnect")

		await expect(
			bestEffort(() => {
				throw failure
			}),
		).resolves.toBeUndefined()
		expect(captureException).toHaveBeenCalledWith(failure)
	})

	// hocuspocus's disconnect is declared as returning void or a promise,
	// so the helper has to accept an effect that returns neither
	it("accepts an effect that returns nothing", async ({ expect }) => {
		const effect = vi.fn()

		await expect(bestEffort(effect)).resolves.toBeUndefined()
		expect(captureException).toHaveBeenCalledTimes(0)
	})
})

const crashCases: { name: string; input: unknown; expected: string }[] = [
	{
		name: "an error's message",
		input: new Error("getaddrinfo ENOTFOUND valkey"),
		expected: "getaddrinfo ENOTFOUND valkey",
	},
	{
		name: "every address a connection failed on",
		input: new AggregateError([
			new Error("connect ECONNREFUSED ::1:6379"),
			new Error("connect ECONNREFUSED 127.0.0.1:6379"),
		]),
		expected: "connect ECONNREFUSED ::1:6379, connect ECONNREFUSED 127.0.0.1:6379",
	},
	{
		name: "the message of an error that groups others",
		input: new AggregateError([new Error("a")], "all failed"),
		expected: "all failed",
	},
	{
		name: "a thrown value that is not an Error",
		input: { code: 7 },
		expected: "{ code: 7 }",
	},
]

describe("reportCrash", { concurrent: false }, () => {
	beforeEach(() => {
		captureException.mockClear()
		close.mockReset()
		close.mockResolvedValue(true)
	})

	it.for(crashCases)(
		"logs $name as one record",
		async ({ input, expected }, { expect }) => {
			const log = stubLog()
			await reportCrash(input, log)

			expect(log.error).toHaveBeenCalledTimes(1)
			expect(log.error).toHaveBeenCalledWith(
				{
					stack:
						input instanceof Error
							? input.stack
							: undefined,
				},
				expected,
			)
		},
	)

	// sentry's own handler has captured the error by then
	it("gives sentry two seconds and does not capture again", async ({
		expect,
	}) => {
		await reportCrash(new Error("boom"), stubLog())

		expect(close).toHaveBeenCalledTimes(1)
		expect(close).toHaveBeenCalledWith(2_000)
		expect(captureException).toHaveBeenCalledTimes(0)
	})

	it("resolves only after the report is sent", async ({ expect }) => {
		let sent = false
		close.mockImplementation(async () => {
			await setImmediate()
			sent = true
			return true
		})
		await reportCrash(new Error("boom"), stubLog())

		expect(sent).toBe(true)
	})

	it("resolves when the reports cannot be sent", async ({ expect }) => {
		close.mockRejectedValue(new Error("sentry unreachable"))

		await expect(
			reportCrash(new Error("boom"), stubLog()),
		).resolves.toBeUndefined()
	})
})
