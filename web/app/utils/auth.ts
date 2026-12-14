// the code core answers a 403 with when the member's role does not allow
// an action. Other 403s are each caller's to explain.
export const ROLE_REFUSAL_CODE = "member.forbidden"

// the code core answers a 403 with when the member does not manage a
// resource, such as tags.
export const RESOURCE_REFUSAL_CODE = "resource_access.forbidden"

// the codes core answers a 403 with when the member's role on a document does
// not allow an action, and when they may not delete every document below one.
export const DOCUMENT_ROLE_REFUSAL_CODE = "document_access.insufficient_role"
export const DOCUMENT_SUBTREE_REFUSAL_CODE =
	"document_access.restricted_subtree"

export interface AuthError {
	message?: string | undefined
	status: number
	statusText: string
	code?: string | undefined
}

export interface AuthResponse {
	error?: AuthError | null
}

export function postAuthDocumentUrl(
	baseUrl: string | undefined,
	next: string | undefined,
	defaultPath = "/",
): string {
	return `${baseUrl || ""}${next ? decodeURIComponent(next) : defaultPath}`
}

// where a refused OIDC sign-in lands. The other providers fail to the same
// page with the same codes, so the marker tells the page that ending the
// OIDC provider's session would help.
export function oidcErrorCallbackUrl(baseUrl: string | undefined): string {
	return `${baseUrl || ""}/auth-error?provider=oidc`
}

// a server redirect to the login page cannot put the hash in next, because
// the server never sees one. The browser keeps it on the login url instead,
// so it is added back here
export function nextUrlWithHash(
	next: string | undefined,
	hash: string,
): string | undefined {
	return next ? next + encodeURIComponent(hash) : undefined
}

// the accept page renders from these parameters before the invitee has a
// session. auth-realtime builds the same link for the invitation email
// (invitationLink in server/auth-realtime/src/auth.ts).
export function acceptInvitationUrl(
	baseUrl: string | undefined,
	invitation: {
		id: string
		email: string
		inviter: string
		organizationName: string
		organizationId: string
	},
): string {
	const query = new URLSearchParams({
		id: invitation.id,
		email: invitation.email,
		inviter: invitation.inviter,
		orgName: invitation.organizationName,
		orgId: invitation.organizationId,
	})

	return `${baseUrl || ""}/accept-invite?${query.toString()}`
}

// whether a login or signup page was opened on the way to accepting an
// invitation. The next path arrives URI-encoded, and a malformed one is no
// invitation.
export function isInvitationRedirect(next: unknown): boolean {
	if (typeof next !== "string") {
		return false
	}

	try {
		return decodeURIComponent(next).startsWith("/accept-invite")
	} catch {
		return false
	}
}

export function postEmailVerificationUrl(
	baseUrl: string | undefined,
	email: string,
): string {
	return `${baseUrl || ""}/verify-email?new=${encodeURIComponent(email)}`
}

// the api client has already shown a refusal by the workspace or document role,
// so a caller skips its own error toast for it.
export function isRoleRefusal(error: unknown): boolean {
	const { statusCode, data } = (error ?? {}) as {
		statusCode?: unknown
		data?: { code?: unknown } | null
	}

	return (
		statusCode === 403 &&
		(data?.code === ROLE_REFUSAL_CODE ||
			data?.code === DOCUMENT_ROLE_REFUSAL_CODE ||
			data?.code === DOCUMENT_SUBTREE_REFUSAL_CODE)
	)
}
