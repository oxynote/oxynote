import { describe, it, vi } from "vitest"
import plugin, { shouldShowAuthErrorToast } from "./electron-auth.client"

describe("electron-auth.client", () => {
	// the desktop wiring is compile-time dead in the client web bundle
	// tests run in — see the NOCOV marker in the plugin
	it("does not subscribe to the auth bridges in web builds", ({ expect }) => {
		const onAuthenticated = vi.fn()
		const onUserUpdated = vi.fn()
		const onAuthError = vi.fn()
		vi.stubGlobal("onAuthenticated", onAuthenticated)
		vi.stubGlobal("onUserUpdated", onUserUpdated)
		vi.stubGlobal("onAuthError", onAuthError)
		const result = plugin(useNuxtApp())

		expect(result).toBeUndefined()
		expect(onAuthenticated).toHaveBeenCalledTimes(0)
		expect(onUserUpdated).toHaveBeenCalledTimes(0)
		expect(onAuthError).toHaveBeenCalledTimes(0)
	})

	it.for([
		{
			name: "bare Unauthorized on /login",
			path: "/login",
			message: "Unauthorized",
			show: false,
		},
		{
			name: "bare Unauthorized outside auth pages",
			path: "/dashboard",
			message: "Unauthorized",
			show: false,
		},
		{
			name: "duplicate credentials on /login",
			path: "/login",
			message: "Invalid email or password",
			show: false,
		},
		{
			name: "credentials failure outside auth pages",
			path: "/dashboard",
			message: "Invalid email or password",
			show: false,
		},
		{
			name: "desktop social sign-in failure on /signup",
			path: "/signup",
			message: "Session expired",
			show: true,
		},
		{
			name: "other auth failure outside auth pages",
			path: "/dashboard",
			message: "Session expired",
			show: true,
		},
	])("auth error toast: $name", ({ path, message, show }, { expect }) => {
		expect(shouldShowAuthErrorToast(path, message)).toBe(show)
	})
})
