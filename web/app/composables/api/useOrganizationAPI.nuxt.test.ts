import { afterEach, beforeEach, describe, it } from "vitest"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
	runInApp,
	mockUploadEndpoint,
} from "./test-helpers"
import useOrganizationAPI from "./useOrganizationAPI"

function makeOrganizationAPI() {
	return runInApp(() => useOrganizationAPI())
}

// creating the composable eagerly loads its query once; refresh() joins
// that in-flight load (or reuses its fresh result) instead of forcing a
// second request, which keeps the call accounting deterministic
describe("useOrganizationAPI", { concurrent: false }, () => {
	// the tests share the app-wide query cache and the test-time endpoint
	// registry, so they cannot interleave
	beforeEach(clearQueryCache)

	afterEach(disposeMockEndpoints)

	describe("uploadOrganizationLogo", () => {
		it("uploads the logo and returns the stored location", async ({
			expect,
		}) => {
			const statsCalls = mockEndpoint(
				"GET",
				"http://test.local/auth-realtime/api/organizations/stats",
				() => ({ availableSlots: 3 }),
			)
			const uploadCalls = mockUploadEndpoint(
				"/api/organizations/logo",
				"/files/organization-logo-1",
			)
			const api = makeOrganizationAPI()
			// settle the eager stats load so its single call is accounted for
			await api.fetchOrganizationStats.refresh()
			const file = new File(["x"], "x.png", { type: "image/png" })
			const location = await api.uploadOrganizationLogo.mutateAsync(file)

			expect(location).toBe("/files/organization-logo-1")
			expect(uploadCalls).toHaveLength(1)
			expect(uploadCalls[0]?.fieldNames).toEqual(["logo"])
			expect(statsCalls).toHaveLength(1)
		})

		it("rejects when the response has no location header", async ({
			expect,
		}) => {
			const statsCalls = mockEndpoint(
				"GET",
				"http://test.local/auth-realtime/api/organizations/stats",
				() => ({ availableSlots: 3 }),
			)
			const uploadCalls = mockUploadEndpoint("/api/organizations/logo")
			const api = makeOrganizationAPI()
			// settle the eager stats load so its single call is accounted for
			await api.fetchOrganizationStats.refresh()
			const file = new File(["x"], "x.png", { type: "image/png" })

			await expect(
				api.uploadOrganizationLogo.mutateAsync(file),
			).rejects.toThrow("missing location header")

			expect(uploadCalls).toHaveLength(1)
			expect(uploadCalls[0]?.fieldNames).toEqual(["logo"])
			expect(statsCalls).toHaveLength(1)
		})
	})

	describe("fetchOrganizationStats", () => {
		it("fetches the organization stats", async ({ expect }) => {
			const statsCalls = mockEndpoint(
				"GET",
				"http://test.local/auth-realtime/api/organizations/stats",
				() => ({ availableSlots: 3 }),
			)
			const api = makeOrganizationAPI()
			const result = await api.fetchOrganizationStats.refresh()

			expect(result.data).toEqual({ availableSlots: 3 })
			expect(statsCalls).toHaveLength(1)
		})
	})
})
