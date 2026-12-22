import { describe, it, vi } from "vitest"
import type { Kysely } from "kysely"
import { createDatabase, createStore, type Database } from "./db.js"

// kysely builds a query by chaining, so the stub returns itself from every
// builder call and answers at the terminal one. This is the only file that
// needs to know that — everywhere else takes a Store.
function stubDb(row: unknown) {
	const chain = {
		select: vi.fn(() => chain),
		where: vi.fn(() => chain),
		innerJoin: vi.fn(() => chain),
		execute: vi.fn().mockResolvedValue([]),
		executeTakeFirst: vi.fn().mockResolvedValue(row),
		executeTakeFirstOrThrow: vi.fn().mockResolvedValue(row),
	}

	const selectFrom = vi.fn(() => chain)
	const deleteFrom = vi.fn(() => chain)
	const db = {
		selectFrom,
		deleteFrom,
		fn: { countAll: () => ({ as: (alias: string) => alias }) },
	} as unknown as Kysely<Database>

	return { store: createStore(db), chain, selectFrom, deleteFrom }
}

describe("createStore", () => {
	describe("totalOrganizationCount", () => {
		it("returns the count the query answered with as a number", async ({
			expect,
		}) => {
			const { store, selectFrom } = stubDb({ count: "7" })

			expect(await store.totalOrganizationCount()).toBe(7)
			expect(selectFrom).toHaveBeenCalledWith("organizations")
		})

		// the count decides whether another organization may be
		// created, so an unanswered query must not read as zero
		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(null)
			chain.executeTakeFirstOrThrow.mockRejectedValue(failure)

			await expect(
				store.totalOrganizationCount(),
			).rejects.toBe(failure)
		})
	})

	describe("organizationMemberCount", () => {
		it("counts the organization's members as a number", async ({
			expect,
		}) => {
			const { store, chain, selectFrom } = stubDb({
				count: "3",
			})

			expect(
				await store.organizationMemberCount("org-1"),
			).toBe(3)
			expect(selectFrom).toHaveBeenCalledWith(
				"organization_members",
			)
			expect(chain.where.mock.calls).toEqual([
				["fk_organization_id", "=", "org-1"],
			])
		})

		it("counts only the members holding the given role", async ({
			expect,
		}) => {
			const { store, chain } = stubDb({ count: "1" })

			expect(
				await store.organizationMemberCount(
					"org-1",
					"owner",
				),
			).toBe(1)
			expect(chain.where.mock.calls).toEqual([
				["fk_organization_id", "=", "org-1"],
				["role", "=", "owner"],
			])
		})

		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(null)
			chain.executeTakeFirstOrThrow.mockRejectedValue(failure)

			await expect(
				store.organizationMemberCount("org-1"),
			).rejects.toBe(failure)
		})
	})

	describe("hasPendingInvitation", () => {
		it("matches a pending, unexpired invitation on the lowercased address", async ({
			expect,
		}) => {
			const { store, chain, selectFrom } = stubDb({
				id: "inv-1",
			})

			expect(
				await store.hasPendingInvitation(
					"Jane@Example.com",
				),
			).toBe(true)
			expect(selectFrom).toHaveBeenCalledWith(
				"organization_invitations",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"email",
				"=",
				"jane@example.com",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"status",
				"=",
				"pending",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"expires_at",
				">",
				expect.any(Date),
			)
		})

		it("reports no invitation when none matches", async ({
			expect,
		}) => {
			const { store } = stubDb(undefined)

			expect(
				await store.hasPendingInvitation(
					"jane@example.com",
				),
			).toBe(false)
		})

		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(undefined)
			chain.executeTakeFirst.mockRejectedValue(failure)

			await expect(
				store.hasPendingInvitation("jane@example.com"),
			).rejects.toBe(failure)
		})
	})

	describe("credentialPasswordHash", () => {
		it("returns the hash of the user's password account", async ({
			expect,
		}) => {
			const { store, chain, selectFrom } = stubDb({
				password: "salt:hash",
			})

			expect(
				await store.credentialPasswordHash(
					"admin@example.com",
				),
			).toBe("salt:hash")
			expect(selectFrom).toHaveBeenCalledWith("users")
			expect(chain.innerJoin).toHaveBeenCalledWith(
				"user_accounts",
				"user_accounts.fk_user_id",
				"users.id",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"users.email",
				"=",
				"admin@example.com",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"user_accounts.provider_id",
				"=",
				"credential",
			)
		})

		it.for([
			{ name: "no such user", input: undefined },
			{
				name: "an account without a password",
				input: { password: null },
			},
		])("returns null for $name", async ({ input }, { expect }) => {
			const { store } = stubDb(input)

			expect(
				await store.credentialPasswordHash(
					"admin@example.com",
				),
			).toBeNull()
		})

		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(undefined)
			chain.executeTakeFirst.mockRejectedValue(failure)

			await expect(
				store.credentialPasswordHash(
					"admin@example.com",
				),
			).rejects.toBe(failure)
		})
	})

	describe("userOrganizationId", () => {
		it("returns the organization the user belongs to", async ({
			expect,
		}) => {
			const { store, chain, selectFrom } = stubDb({
				fk_organization_id: "org-1",
			})

			expect(await store.userOrganizationId("user-1")).toBe(
				"org-1",
			)
			expect(selectFrom).toHaveBeenCalledWith(
				"organization_members",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"fk_user_id",
				"=",
				"user-1",
			)
			expect(chain.select).toHaveBeenCalledWith(
				"fk_organization_id",
			)
		})

		it("returns null when the user belongs to no organization", async ({
			expect,
		}) => {
			const { store } = stubDb(undefined)

			expect(
				await store.userOrganizationId("user-1"),
			).toBeNull()
		})

		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(undefined)
			chain.executeTakeFirst.mockRejectedValue(failure)

			await expect(
				store.userOrganizationId("user-1"),
			).rejects.toBe(failure)
		})
	})

	describe("hasOAuthConsent", () => {
		const issuedAt = new Date("2026-01-02T03:04:05Z")

		it("matches a consent of the client and the user given before the token was issued", async ({
			expect,
		}) => {
			const { store, chain, selectFrom } = stubDb({
				client_id: "client-1",
			})

			expect(
				await store.hasOAuthConsent(
					"client-1",
					"user-1",
					issuedAt,
				),
			).toBe(true)
			expect(selectFrom).toHaveBeenCalledWith(
				"oauth_consents",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"client_id",
				"=",
				"client-1",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"fk_user_id",
				"=",
				"user-1",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"created_at",
				"<=",
				issuedAt,
			)
		})

		// revoking a client deletes the row, which is what cuts off the
		// access tokens it already holds
		it("reports no consent when the row is gone", async ({
			expect,
		}) => {
			const { store } = stubDb(undefined)

			expect(
				await store.hasOAuthConsent(
					"client-1",
					"user-1",
					issuedAt,
				),
			).toBe(false)
		})

		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(undefined)
			chain.executeTakeFirst.mockRejectedValue(failure)

			await expect(
				store.hasOAuthConsent(
					"client-1",
					"user-1",
					issuedAt,
				),
			).rejects.toBe(failure)
		})
	})

	describe("deleteOAuthRefreshTokens", () => {
		it("deletes the user's tokens of the client the consent names", async ({
			expect,
		}) => {
			const { store, chain, selectFrom, deleteFrom } =
				stubDb(undefined)
			await store.deleteOAuthRefreshTokens(
				"consent-1",
				"user-1",
			)

			expect(deleteFrom.mock.calls).toEqual([
				["oauth_refresh_tokens"],
			])
			expect(selectFrom.mock.calls).toEqual([
				["oauth_consents"],
			])
			expect(chain.where.mock.calls).toEqual([
				["fk_user_id", "=", "user-1"],
				["id", "=", "consent-1"],
				["fk_user_id", "=", "user-1"],
				["client_id", "in", chain],
			])
			expect(chain.execute).toHaveBeenCalledTimes(1)
		})

		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(undefined)
			chain.execute.mockRejectedValue(failure)

			await expect(
				store.deleteOAuthRefreshTokens(
					"consent-1",
					"user-1",
				),
			).rejects.toBe(failure)
		})
	})

	describe("memberRole", () => {
		it("returns the role of the membership matching both the user and the organization", async ({
			expect,
		}) => {
			const { store, chain, selectFrom } = stubDb({
				role: "member",
			})

			expect(await store.memberRole("user-1", "org-1")).toBe(
				"member",
			)
			expect(selectFrom).toHaveBeenCalledWith(
				"organization_members",
			)
			expect(chain.select).toHaveBeenCalledWith("role")
			expect(chain.where).toHaveBeenCalledWith(
				"fk_user_id",
				"=",
				"user-1",
			)
			expect(chain.where).toHaveBeenCalledWith(
				"fk_organization_id",
				"=",
				"org-1",
			)
		})

		it("returns null when the user has left", async ({
			expect,
		}) => {
			const { store } = stubDb(undefined)

			expect(await store.memberRole("user-1", "org-1")).toBe(
				null,
			)
		})

		it("propagates a failed query", async ({ expect }) => {
			const failure = new Error("connection terminated")
			const { store, chain } = stubDb(undefined)
			chain.executeTakeFirst.mockRejectedValue(failure)

			await expect(
				store.memberRole("user-1", "org-1"),
			).rejects.toBe(failure)
		})
	})
})

describe("createDatabase", () => {
	it("closes the underlying connection pool", async ({ expect }) => {
		// the pg pool is lazy and never dialled, so closing it is safe
		// without a database.
		const handle = createDatabase(
			"postgresql://devuser:devpass@localhost:5432/devdb",
		)

		await expect(handle.close()).resolves.toBeUndefined()
	})
})
