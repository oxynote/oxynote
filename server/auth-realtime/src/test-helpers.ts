import { vi, type Mock } from "vitest"
import type * as Y from "yjs"
import type { CoreClient } from "./core.js"
import type { Store } from "./db.js"
import type { Env } from "./env.js"
import type { Logger } from "./logging.js"
import type { PMNode } from "./operations.js"

export type StubStore = {
	[K in keyof Store]: Mock<Store[K]>
}

// the store as its callers see it: questions with answers. Defaults
// describe an editor who belongs to an organization with another admin,
// and a client whose consent still stands, so a test states only the
// condition it is about.
export function stubStore(): StubStore {
	return {
		totalOrganizationCount: vi.fn().mockResolvedValue(0),
		organizationMemberCount: vi.fn().mockResolvedValue(2),
		hasPendingInvitation: vi.fn().mockResolvedValue(true),
		credentialPasswordHash: vi.fn().mockResolvedValue(null),
		userOrganizationId: vi.fn().mockResolvedValue("org-1"),
		hasOAuthConsent: vi.fn().mockResolvedValue(true),
		deleteOAuthRefreshTokens: vi.fn().mockResolvedValue(undefined),
		memberRole: vi.fn().mockResolvedValue("member"),
	}
}

// textParagraph returns a paragraph carrying uid and holding text.
export function textParagraph(uid: string, text: string): PMNode {
	return {
		type: "paragraph",
		attrs: { uid },
		content: [{ type: "text", text }],
	}
}

// the serialized XML of one of a document's fragments. toJSON is the
// string-typed reader; toString comes off yjs's untyped base class.
export function fragmentXml(doc: Y.Doc, name: string): string {
	return doc.getXmlFragment(name).toJSON()
}

export type StubCore = {
	[K in keyof CoreClient]: Mock<CoreClient[K]>
}

// a fully wired core client whose every call resolves. A test that
// cares about one call overrides it and reads the others' call counts,
// which is what makes "nothing else was persisted" assertable.
export function stubCore(): StubCore {
	return {
		sendEmail: vi.fn().mockResolvedValue(undefined),
		initializeOrganization: vi.fn().mockResolvedValue(undefined),
		teardownOrganization: vi.fn().mockResolvedValue(undefined),
		leaveOrganization: vi.fn().mockResolvedValue(undefined),
		refreshTrees: vi.fn().mockResolvedValue(undefined),
		fetchBranches: vi.fn().mockResolvedValue([]),
		fetchBranchContent: vi.fn().mockResolvedValue({
			documentName: "Doc",
			content: { type: "doc", content: [] },
			icon: "lucide:file",
			rawContent: null,
		}),
		storeBranchContent: vi.fn().mockResolvedValue(undefined),
		fetchDocumentRole: vi.fn().mockResolvedValue("editor"),
		mergeBranches: vi.fn().mockResolvedValue({
			status: 200,
			data: {
				documentName: "Doc",
				content: { type: "doc", content: [] },
				icon: "lucide:file",
			},
		}),
		createBranch: vi.fn().mockResolvedValue({
			status: 200,
			data: { branchId: "branch-2" },
		}),
		updateBranch: vi.fn().mockResolvedValue({
			status: 200,
			data: { branchId: "branch-1" },
		}),
		deleteBranch: vi.fn().mockResolvedValue({
			status: 204,
			data: null,
		}),
	}
}

export type StubLogger = {
	[K in keyof Logger]: K extends "error"
		? Logger["error"] & Mock<Logger["error"]>
		: Mock<Logger[K]>
}

// a logger that records instead of writing, so a suite neither prints nor
// has to spy on the console to assert what a code path logged.
export function stubLog(): StubLogger {
	return {
		debug: vi.fn(),
		info: vi.fn(),
		warn: vi.fn(),
		error: vi.fn<Logger["error"]>() as Logger["error"] &
			Mock<Logger["error"]>,
	}
}

// a complete, valid configuration. Tests override only the field under
// test so an unrelated env change cannot quietly alter what they assert.
export function testEnv(overrides: Partial<Env> = {}): Env {
	return {
		coreUrl: "http://core:8080",
		databaseDSN: "postgresql://devuser:devpass@postgres/devdb",
		valkeyDsn: "redis://valkey:6379",
		listenHost: undefined,
		listenPort: 8081,
		publicAuthBaseUrl: "http://localhost:8080/auth-realtime",
		authOrigin: "http://localhost:8080",
		betterAuthSecret: "sup3rs3cr3t",
		cookieDomain: "localhost",
		frontendUrl: "http://localhost:8080",
		organizationInvitationUrl:
			"http://localhost:8080/accept-invite",
		trustedOrigins: ["http://localhost:8080"],
		mcpResource: "http://localhost:8080/core/api/mcp",
		mcpTokenIssuer: "http://localhost:8080/api/auth",
		socialProviders: {},
		oidc: undefined,
		passwordLoginEnabled: true,
		maxOrganizations: 100,
		maxOrganizationMembers: 5,
		emailEnabled: true,
		logLevel: "INFO",
		...overrides,
	}
}
