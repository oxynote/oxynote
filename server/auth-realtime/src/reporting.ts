import { format } from "node:util"
import * as Sentry from "@sentry/node"
import type { Logger } from "./logging.js"

// runs work whose failure the caller must still see, reporting the error on
// its way out. The frameworks this service hands callbacks to swallow the
// cause — better-auth turns a rejected hook into a failed request and
// hocuspocus into a refused connection — so without this the only trace of
// what went wrong is a status code.
export async function reported<T>(run: () => Promise<T>): Promise<T> {
	try {
		return await run()
	} catch (err) {
		Sentry.captureException(err)
		throw err
	}
}

// runs an effect whose failure must not fail the caller: the work it
// belongs to has already succeeded and the caller has nothing useful to do
// about it. The error is reported and swallowed, so the failure is visible
// without being fatal.
export async function bestEffort(run: () => unknown): Promise<void> {
	try {
		await run()
	} catch (err) {
		Sentry.captureException(err)
	}
}

// logs an error nothing caught and waits until sentry has sent it. Sentry
// captures such an error itself, but it does not wait for the report when
// the process has a handler of its own.
export async function reportCrash(err: unknown, log: Logger): Promise<void> {
	log.error(
		{ stack: err instanceof Error ? err.stack : undefined },
		crashMessage(err),
	)

	await bestEffort(() => Sentry.close(2_000))
}

// a connection that failed on several addresses has no message of its own.
function crashMessage(err: unknown): string {
	if (err instanceof AggregateError && err.message === "") {
		return err.errors.map(crashMessage).join(", ")
	}

	return err instanceof Error ? err.message : format(err)
}
