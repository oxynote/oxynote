import type { MiddlewareHandler } from "hono"

// the packaged desktop app loads its pages from this origin. It is trusted
// here and not through the env, because that list also feeds Better Auth's
// checks, and the app reaches Better Auth only from its main process.
const DESKTOP_ORIGIN = "oxynote://app"

// clientOrigins lists the origins our own clients load their pages from.
export function clientOrigins(trustedOrigins: string[]): string[] {
	return [...trustedOrigins, DESKTOP_ORIGIN]
}

// requireClientOrigin refuses a request from a page that is not ours. CORS
// does not cover WebSockets, and a browser sends the session cookie with one
// from any page on the same site. A client that is not a browser sends no
// origin.
export function requireClientOrigin(
	trustedOrigins: string[],
): MiddlewareHandler {
	const origins = clientOrigins(trustedOrigins)

	return async (c, next) => {
		const origin = c.req.header("Origin")

		if (
			origin &&
			!origins.includes(origin) &&
			URL.parse(origin)?.host !== c.req.header("Host")
		) {
			return c.json({ error: "origin not allowed" }, 403)
		}

		await next()
	}
}
