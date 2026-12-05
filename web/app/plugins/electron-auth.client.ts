import { showToastMessage } from "~/components/toast"

const AUTH_PAGES = new Set([
	"/login",
	"/signup",
	"/verify-email",
	"/reset-password",
	"/forgot-password",
])

/** The login page owns its own errors; the desktop bridge must not add a raw second toast. */
export function shouldShowAuthErrorToast(path: string, message: string): boolean {
	if (AUTH_PAGES.has(path)) return false
	const text = message.trim().toLowerCase()
	return text !== "unauthorized" && !text.includes("invalid email or password")
}

// Desktop-only: subscribes to Better Auth's renderer bridges exposed by
// electron/preload.ts (setupRenderer). When main signals that a sign-in or
// user-update completed via the oxynote:// deep-link, this kicks the
// composable to refetch — cache-key knowledge stays inside useAuthSession.
// Tree-shaken out of web builds via the __DESKTOP_BUILD__ literal.
export default defineNuxtPlugin((nuxtApp) => {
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
		const path = nuxtApp.$router.currentRoute.value.path
		if (!shouldShowAuthErrorToast(path, ctx.message)) return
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
