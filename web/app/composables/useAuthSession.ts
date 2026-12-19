import { toCacheKey } from "@pinia/colada"
import { AUTH_QUERY_KEYS } from "./api/useAuthAPI"

export const AUTH_SESSION_QUERY_KEYS = {
	root: ["auth", "session"] as const,
	organization: ["auth", "organization"] as const,
	accounts: ["auth", "accounts"] as const,
}

export default function () {
	const nuxtApp = useNuxtApp()
	const { $authClient } = nuxtApp
	const queryCache = useQueryCache()
	const { reset: resetEditor } = useEditorStore()
	const signedOut = useSignedOut()

	// `$host` is typed as optional because web builds don't have it. In
	// desktop builds the preload always exposes it; a missing bridge here is
	// a setup bug, not a recoverable state — fail loudly so we never silently
	// fall through to the renderer's $authClient (which has no credentials).
	function getHost(): NonNullable<typeof nuxtApp.$host> {
		if (!nuxtApp.$host) {
			throw new Error("useAuthSession: $host bridge missing in desktop build")
		}
		return nuxtApp.$host
	}

	// All branches below collapse at build time via Vite's __DESKTOP_BUILD__
	// define. The desktop bundle ends up with only IPC calls; the web bundle
	// with only $authClient calls. This is the security boundary: in the
	// desktop renderer there is no code path that could carry a session
	// cookie — every authenticated op round-trips through main.
	const fetchAuthSession = useQuery({
		key: AUTH_SESSION_QUERY_KEYS.root,
		query: async () => {
			// `as never` keeps the function's inferred return type equal to the
			// direct-call branch — using `Awaited<ReturnType<typeof X>>` here
			// resolves generic defaults differently from a real call expression
			// and widens the type, breaking CFA narrowing at consumer sites.
			// Runtime is unaffected: the IPC handler returns the same `{ data,
			// error }` shape as the direct call.
			if (__DESKTOP_BUILD__) {
				return (await getHost().auth.getSession()) as never
			}
			return await $authClient.getSession()
		},
		refetchOnMount: false,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 3 * 60 * 1000, // 3mins
		autoRefetch: true,
	})
	const fetchOrganization = useQuery({
		key: AUTH_SESSION_QUERY_KEYS.organization,
		query: async () => {
			// See `as never` rationale on fetchAuthSession above.
			if (__DESKTOP_BUILD__) {
				return (await getHost().auth.getFullOrganization()) as never
			}
			// without a limit, better-auth returns at most 100 members. The
			// role checks below need the user's own entry, so ask for all.
			return await $authClient.organization.getFullOrganization({
				query: { membersLimit: Number.MAX_SAFE_INTEGER },
			})
		},
		refetchOnMount: false,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 3 * 60 * 1000, // 3mins
		autoRefetch: true,
	})

	// the signed-in user's own entry in the member list holds their role.
	// The role is null until the session and the member list have loaded.
	// While it is null, the check allows everything, so no action is hidden.
	// This is safe because the server checks each request anyway.
	const role = computed(() => {
		const userId = fetchAuthSession.state.value.data?.data?.user.id
		const memberRole = fetchOrganization.state.value.data?.data?.members.find(
			(m) => m.userId === userId,
		)?.role

		return isRole(memberRole) ? memberRole : null
	})
	const canRoleManage = computed(
		() => role.value === null || role.value === "owner",
	)

	const fetchAccounts = useQuery({
		key: AUTH_SESSION_QUERY_KEYS.accounts,
		// unlike the session/organization queries, the account list is only
		// read by the settings surfaces — don't fire it (and 401) on
		// signed-out pages.
		enabled: () => Boolean(fetchAuthSession.state.value.data?.data),
		query: async () => {
			// See `as never` rationale on fetchAuthSession above.
			if (__DESKTOP_BUILD__) {
				return (await getHost().auth.listAccounts()) as never
			}
			return await $authClient.listAccounts()
		},
		refetchOnMount: false,
		refetchOnWindowFocus: false,
		refetchOnReconnect: false,
		staleTime: 3 * 60 * 1000, // 3mins
		autoRefetch: true,
	})

	// a "credential" account is better-auth's marker for an email-password
	// credential — its presence means the user has a password set.
	const hasPassword = computed(() =>
		Boolean(
			fetchAccounts.state.value.data?.data?.some(
				(account) => account.providerId === "credential",
			),
		),
	)

	async function updateSessionOnInviteAccept(orgId: string) {
		const args = { organizationId: orgId }
		// See `as never` rationale on fetchAuthSession above.
		const res = __DESKTOP_BUILD__
			? ((await getHost().auth.setActiveOrganization(args)) as never)
			: await $authClient.organization.setActive(args)
		if (res.error) {
			return false
		}

		await fetchAuthSession.refetch()
		const orgRes = await fetchOrganization.refetch()

		return orgRes.data?.data?.id === orgId
	}

	async function safeSignOut() {
		// set before the request, because the open page can get a 401 as soon
		// as the server has dropped the session.
		signedOut.value = true

		if (__DESKTOP_BUILD__) {
			// window.signOut clears main's electron-store session; renderer
			// query cache is still cleared below.
			await window.signOut()
		}

		// See `as never` rationale on fetchAuthSession above.
		const res = __DESKTOP_BUILD__
			? ({ data: null, error: null } as never)
			: await $authClient.signOut()

		if (res.error) {
			signedOut.value = false

			return res
		}

		// a navigation during the request still saw the old session, and that
		// cleared the mark.
		signedOut.value = true

		// every cached query belongs to the user who signed out, so the next
		// one in this tab must not see it. Only the auth config stays. A
		// mounted query keeps an entry removed from the cache, data and all,
		// so each entry is emptied in place and marked stale instead.
		const authConfigKey = toCacheKey(AUTH_QUERY_KEYS.config)
		queryCache
			.getEntries({ predicate: (e) => e.keyHash !== authConfigKey })
			.forEach((e) => {
				e.placeholderData = null
				queryCache.setEntryState(e, {
					status: "pending",
					data: undefined,
					error: null,
				})
				queryCache.invalidate(e)
			})
		resetEditor()

		// the login page shows the default admin password from the auth
		// config. The cached config can be up to five minutes old, so fetch
		// it again. "all" also refetches it when no page uses it.
		await queryCache.invalidateQueries({ key: AUTH_QUERY_KEYS.config }, "all")

		return res
	}

	// In desktop, sign-in is kicked off via Better Auth's window.requestAuth
	// (opens the system browser, deep-links back to oxynote:// on success).
	// The composable returns a synthetic success so call sites don't need to
	// branch; the real outcome arrives later via onAuthenticated/onAuthError
	// (wired in app/plugins/electron-auth.client.ts).
	function signInSocial(...args: Parameters<typeof $authClient.signIn.social>) {
		if (__DESKTOP_BUILD__) {
			const params = args[0] as { provider?: string }
			void window.requestAuth({ provider: params.provider })
			return Promise.resolve({ data: null, error: null }) as never
		}
		return $authClient.signIn.social(...args)
	}

	function signInEmailPassword(
		...args: Parameters<typeof $authClient.signIn.email>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.signInEmailPassword(args[0]) as never
		}
		return $authClient.signIn.email(...args)
	}

	function requestPasswordReset(
		...args: Parameters<typeof $authClient.requestPasswordReset>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.requestPasswordReset(args[0]) as never
		}
		return $authClient.requestPasswordReset(...args)
	}

	// no __DESKTOP_BUILD__ branch: the reset page is only ever reached
	// through the emailed link, which opens in a regular browser — the
	// desktop bundle never executes this.
	function resetPassword(
		...args: Parameters<typeof $authClient.resetPassword>
	) {
		return $authClient.resetPassword(...args)
	}

	// signup also rides the IPC bridge on desktop: it signs the user in,
	// and the session must land in main's store, never in the renderer.
	function signUpEmailPassword(
		...args: Parameters<typeof $authClient.signUp.email>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.signUpEmailPassword(args[0]) as never
		}
		return $authClient.signUp.email(...args)
	}

	// Web-only effect: when this page was opened by Electron via requestAuth(),
	// $authClient.ensureElectronRedirect() arms the redirect back to oxynote://
	// once OAuth completes. No-op when the page wasn't opened from Electron.
	// In desktop builds, the sign-in page lives inside the Electron window and
	// triggers the system-browser flow itself, so there's nothing to redirect.
	function setupSignInRedirect() {
		if (__DESKTOP_BUILD__) return undefined
		return $authClient.ensureElectronRedirect()
	}

	function changePassword(
		...args: Parameters<typeof $authClient.changePassword>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.changePassword(args[0]) as never
		}
		return $authClient.changePassword(...args)
	}

	function updateUser(...args: Parameters<typeof $authClient.updateUser>) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.updateUser(args[0]) as never
		}
		return $authClient.updateUser(...args)
	}

	function changeEmail(...args: Parameters<typeof $authClient.changeEmail>) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.changeEmail(args[0]) as never
		}
		return $authClient.changeEmail(...args)
	}

	function deleteUser(...args: Parameters<typeof $authClient.deleteUser>) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.deleteUser(args[0]) as never
		}
		return $authClient.deleteUser(...args)
	}

	function checkOrganizationSlug(
		...args: Parameters<typeof $authClient.organization.checkSlug>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.checkOrganizationSlug(args[0]) as never
		}
		return $authClient.organization.checkSlug(...args)
	}

	function createOrganization(
		...args: Parameters<typeof $authClient.organization.create>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.createOrganization(args[0]) as never
		}
		return $authClient.organization.create(...args)
	}

	function setActiveOrganization(
		...args: Parameters<typeof $authClient.organization.setActive>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.setActiveOrganization(args[0]) as never
		}
		return $authClient.organization.setActive(...args)
	}

	function acceptOrganizationInvitation(
		...args: Parameters<typeof $authClient.organization.acceptInvitation>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.acceptOrganizationInvitation(args[0]) as never
		}
		return $authClient.organization.acceptInvitation(...args)
	}

	function updateOrganization(
		...args: Parameters<typeof $authClient.organization.update>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.updateOrganization(args[0]) as never
		}
		return $authClient.organization.update(...args)
	}

	function inviteOrganizationMember(
		...args: Parameters<typeof $authClient.organization.inviteMember>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.inviteOrganizationMember(args[0]) as never
		}
		return $authClient.organization.inviteMember(...args)
	}

	function cancelOrganizationInvitation(
		...args: Parameters<typeof $authClient.organization.cancelInvitation>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.cancelOrganizationInvitation(args[0]) as never
		}
		return $authClient.organization.cancelInvitation(...args)
	}

	function removeOrganizationMember(
		...args: Parameters<typeof $authClient.organization.removeMember>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.removeOrganizationMember(args[0]) as never
		}
		return $authClient.organization.removeMember(...args)
	}

	function updateOrganizationMemberRole(
		...args: Parameters<typeof $authClient.organization.updateMemberRole>
	) {
		if (__DESKTOP_BUILD__) {
			return getHost().auth.updateOrganizationMemberRole(args[0]) as never
		}
		return $authClient.organization.updateMemberRole(...args)
	}

	return {
		fetchAuthSession,
		fetchOrganization,
		fetchAccounts,
		canRoleManage,
		hasPassword,
		updateSessionOnInviteAccept,
		safeSignOut,
		signInSocial,
		signInEmailPassword,
		signUpEmailPassword,
		requestPasswordReset,
		resetPassword,
		changePassword,
		setupSignInRedirect,
		updateUser,
		changeEmail,
		deleteUser,
		checkOrganizationSlug,
		createOrganization,
		setActiveOrganization,
		acceptOrganizationInvitation,
		updateOrganization,
		inviteOrganizationMember,
		cancelOrganizationInvitation,
		removeOrganizationMember,
		updateOrganizationMemberRole,
	}
}
