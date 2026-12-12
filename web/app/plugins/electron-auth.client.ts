import { showToastMessage } from "~/components/toast"

const DEEP_LINK_AUTH_PATH = "/electron/token"

function extractAuthErrorPath(path: unknown): string {
	if (typeof path === "string") {
		try {
			return new URL(path).pathname
		} catch {
			return path
		}
	}
	if (path instanceof URL) {
		return path.pathname
	}
	if (path && typeof path === "object") {
		const candidate =
			(path as { pathname?: unknown }).pathname ??
			(path as { href?: unknown }).href ??
			(path as { url?: unknown }).url
		if (typeof candidate === "string") {
			return extractAuthErrorPath(candidate)
		}
	}
	return ""
}

// @better-auth/electron forwards every failed authClient fetch to onAuthError.
// Renderer-initiated IPC calls in electron/auth-ipc.ts already return
// { data, error } to their callers (which display localized toasts), and
// signed-out session/org checks are expected to 401. Only the out-of-band
// deep-link token exchange has no renderer caller awaiting its result.
export function shouldShowAuthError(ctx: {
	path?: unknown
	message?: string
}): boolean {
	if (!ctx.message) {
		return false
	}

	const pathname = extractAuthErrorPath(ctx.path)
	return (
		pathname === DEEP_LINK_AUTH_PATH || pathname.endsWith(DEEP_LINK_AUTH_PATH)
	)
}

// Desktop-only: subscribes to Better Auth's renderer bridges exposed by
// electron/preload.ts (setupRenderer). When main signals that a sign-in or
// user-update completed via the oxynote:// deep-link, this kicks the
// composable to refetch — cache-key knowledge stays inside useAuthSession.
// Tree-shaken out of web builds via the __DESKTOP_BUILD__ literal.
export default defineNuxtPlugin(() => {
	if (!__DESKTOP_BUILD__) return

	// NOCOV: desktop-only wiring below; __DESKTOP_BUILD__ is literal false
	// in web and test bundles.
	const { fetchAuthSession, fetchOrganization } = useAuthSession()

	const unsubscribeAuthenticated = window.onAuthenticated(async () => {
		await Promise.all([fetchAuthSession.refetch(), fetchOrganization.refetch()])
		// The renderer was sitting on /login or /signup while the OAuth
		// handoff happened out-of-band; the global middleware only fires on
		// route changes, so trigger a navigation so it re-evaluates against
		// the now-authenticated state.
		await navigateTo("/", { replace: true })
	})

	const unsubscribeUserUpdated = window.onUserUpdated(() => {
		void fetchAuthSession.refetch()
	})

	const unsubscribeAuthError = window.onAuthError((ctx) => {
		if (!shouldShowAuthError(ctx)) {
			return
		}

		// TODO redirect to login?
		showToastMessage("error", ctx.message)
	})

	if (import.meta.hot) {
		import.meta.hot.dispose(() => {
			unsubscribeAuthenticated()
			unsubscribeUserUpdated()
			unsubscribeAuthError()
		})
	}
})
