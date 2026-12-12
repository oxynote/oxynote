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
	it.for([
		{
			label: "allows full deep-link token URL",
			ctx: {
				path: "http://localhost:8080/api/auth/electron/token",
				message: "Invalid token",
			},
			expected: true,
		},
		{
			label: "allows relative deep-link token path",
			ctx: {
				path: "/electron/token",
				message: "Invalid token",
			},
			expected: true,
		},
		{
			label: "suppresses email sign-in errors",
			ctx: {
				path: "http://localhost:8080/api/auth/sign-in/email",
				message: "Invalid email or password",
			},
			expected: false,
		},
		{
			label: "suppresses signed-out organization errors",
			ctx: {
				path: "http://localhost:8080/api/auth/organization/get-full-organization?membersLimit=100",
				message: "Unauthorized",
			},
			expected: false,
		},
		{
			label: "suppresses signed-out session errors",
			ctx: {
				path: "http://localhost:8080/api/auth/get-session",
				message: "Unauthorized",
			},
			expected: false,
		},
		{
			label: "suppresses sign-out errors",
			ctx: {
				path: "http://localhost:8080/api/auth/sign-out",
				message: "Unauthorized",
			},
			expected: false,
		},
		{
			label: "suppresses errors with non-string path",
			ctx: {
				path: {},
				message: "Unauthorized",
			},
			expected: false,
		},
		{
			label: "suppresses errors with missing path",
			ctx: {
				path: undefined,
				message: "Unauthorized",
			},
			expected: false,
		},
		{
			label: "suppresses errors with empty message",
			ctx: {
				path: "/electron/token",
				message: "",
			},
			expected: false,
		},
	])("$label", ({ ctx, expected }, { expect }) => {
		expect(shouldShowAuthError(ctx)).toBe(expected)
	})
})
