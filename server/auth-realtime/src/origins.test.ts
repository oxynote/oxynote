import { Hono } from "hono"
import { describe, it } from "vitest"
import { clientOrigins, requireClientOrigin } from "./origins.js"

const TRUSTED = ["https://docs.example.com"]

describe("clientOrigins", () => {
	it("adds the desktop app to the trusted origins", ({ expect }) => {
		expect(clientOrigins(TRUSTED)).toEqual([
			"https://docs.example.com",
			"oxynote://app",
		])
	})
})

describe("requireClientOrigin", () => {
	it.for([
		{
			name: "a trusted origin",
			origin: "https://docs.example.com",
			status: 200,
		},
		{
			name: "the desktop app",
			origin: "oxynote://app",
			status: 200,
		},
		{
			name: "the origin of the request's own host",
			origin: "http://core.test",
			status: 200,
		},
		{
			name: "no origin",
			origin: undefined,
			status: 200,
		},
		{
			name: "a sibling subdomain",
			origin: "https://wiki.example.com",
			status: 403,
		},
		{
			name: "another port of the same host",
			origin: "http://core.test:8090",
			status: 403,
		},
		{
			name: "an opaque origin",
			origin: "null",
			status: 403,
		},
	])(
		"answers $status to $name",
		async ({ origin, status }, { expect }) => {
			const app = new Hono()
			app.get("/", requireClientOrigin(TRUSTED), (c) =>
				c.text("ok"),
			)

			const res = await app.request("/", {
				headers: {
					Host: "core.test",
					...(origin ? { Origin: origin } : {}),
				},
			})

			expect(res.status).toBe(status)
		},
	)
})
