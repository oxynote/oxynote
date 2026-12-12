import { describe, it, vi } from "vitest"
import plugin, { shouldShowAuthError } from "./electron-auth.client"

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
})

describe("shouldShowAuthError", () => {
	it("allows out-of-band deep-link token exchange errors", ({ expect }) => {
		expect(
			shouldShowAuthError({
				path: "http://localhost:8080/api/auth/electron/token",
				message: "Invalid token",
			}),
		).toBe(true)

		expect(
			shouldShowAuthError({
				path: "/electron/token",
				message: "Invalid token",
			}),
		).toBe(true)

		expect(
			shouldShowAuthError({
				path: new URL("https://app.oxynote.dev/api/auth/electron/token"),
				message: "Token expired",
			}),
		).toBe(true)

		expect(
			shouldShowAuthError({
				path: { pathname: "/api/auth/electron/token" },
				message: "Token expired",
			}),
		).toBe(true)
	})

	it("suppresses renderer-initiated IPC errors and signed-out 401s", ({
		expect,
	}) => {
		expect(
			shouldShowAuthError({
				path: "http://localhost:8080/api/auth/sign-in/email",
				message: "Invalid email or password",
			}),
		).toBe(false)

		expect(
			shouldShowAuthError({
				path: "http://localhost:8080/api/auth/organization/get-full-organization?membersLimit=100",
				message: "Unauthorized",
			}),
		).toBe(false)

		expect(
			shouldShowAuthError({
				path: "http://localhost:8080/api/auth/get-session",
				message: "Unauthorized",
			}),
		).toBe(false)

		expect(
			shouldShowAuthError({
				path: "http://localhost:8080/api/auth/sign-out",
				message: "Unauthorized",
			}),
		).toBe(false)
	})

	it("suppresses errors with missing path or message", ({ expect }) => {
		expect(
			shouldShowAuthError({ path: undefined, message: "Unauthorized" }),
		).toBe(false)
		expect(shouldShowAuthError({ path: "/electron/token", message: "" })).toBe(
			false,
		)
	})
})
