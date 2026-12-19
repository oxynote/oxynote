import { redirectToLogin } from "~/plugins/03.api-fetch"

export default defineNuxtRouteMiddleware(async (to) => {
	// The desktop-auth handoff page is only ever reached as the OAuth
	// callback target; let it mount unconditionally so it can either fire
	// the deep link or fall back to /login itself. The verify-email info
	// page must render for signed-out visitors (fresh email-password
	// signups) and signed-in ones (change-email confirmations) alike, so
	// neither the auth gate nor the skipAuth redirect may touch it. The
	// auth-error page reports a failed authorization to whoever landed on
	// it, signed in or not, and either redirect would drop that report.
	if (
		to.name === "desktop-auth" ||
		to.name === "verify-email" ||
		to.name === "auth-error"
	) {
		return
	}

	const nuxtApp = useNuxtApp()
	const { fetchAuthSession, fetchOrganization } = useAuthSession()
	const signedOut = useSignedOut()

	const sessionReq = await fetchAuthSession.refresh()
	const session = sessionReq.data?.data?.session

	// the desktop app signs in without a page load, so the state stays.
	if (session) {
		signedOut.value = false
	}

	if (to.name === "accept-invite") {
		// only 1 organization can be joined per user
		if (session?.activeOrganizationId) {
			return nuxtApp.runWithContext(() => navigateTo("/", { replace: true }))
		}

		return // do nothing, allow to proceed
	}

	if (session && !session.activeOrganizationId && to.name !== "onboarding") {
		// an invitee who has just logged in has no workspace yet, but the
		// invitation they came from is where they should go, not onboarding
		const nextUrl = to.query.next
		if (to.meta.skipAuth && isInvitationRedirect(nextUrl)) {
			return nuxtApp.runWithContext(() =>
				navigateTo(decodeURIComponent(nextUrl as string), { replace: true }),
			)
		}

		return nuxtApp.runWithContext(() =>
			navigateTo({ name: "onboarding" }, { replace: true }),
		)
	} else if (session?.activeOrganizationId && to.name === "onboarding") {
		return nuxtApp.runWithContext(() => navigateTo("/", { replace: true }))
	}

	if (!session && !to.meta.skipAuth) {
		// "/" is the post-login default anyway, so a `next` param pointing at
		// it is noise in the login URL
		return redirectToLogin(
			to.fullPath === "/" ? undefined : to.fullPath,
			true,
			nuxtApp,
		)
	} else if (session && to.meta.skipAuth) {
		const nextUrl = to.query.next as string | undefined
		if (nextUrl) {
			return nuxtApp.runWithContext(() => {
				return navigateTo(decodeURIComponent(nextUrl), { replace: true })
			})
		}

		return nuxtApp.runWithContext(() => navigateTo("/", { replace: true }))
	}

	if (session && to.path === "/") {
		const orgName = (await fetchOrganization.refresh()).data?.data?.slug
		if (!orgName) {
			return redirectToLogin(to.fullPath, true, nuxtApp)
		}

		// created here, not at the top of the middleware: a query
		// instantiated outside a component fetches immediately, and an
		// unauthenticated tree fetch 401s, which the API client turns into a
		// redirect to /login — looping forever on the login page itself.
		// awaited because runWithContext hands back a promise on the server,
		// where it runs the callback inside the request's async context;
		// destructuring the bare return works on the client and is
		// undefined in SSR.
		const { fetchDocumentTree } = await nuxtApp.runWithContext(() =>
			useDocumentAPI(),
		)
		const docTree = await fetchDocumentTree.refresh()

		const firstDoc = firstOpenableDocument(docTree.data ?? [])
		if (!firstDoc) {
			return nuxtApp.runWithContext(() => {
				return navigateTo(`/${createNameSlug(orgName)}`, {
					replace: true,
				})
			})
		}

		return nuxtApp.runWithContext(() => {
			return navigateTo(
				`/${createNameSlug(orgName)}/${createNameSlugWithId(firstDoc.documentName, firstDoc.id)}`,
				{
					replace: true,
				},
			)
		})
	} else if (!session && to.path === "/") {
		return redirectToLogin(undefined, true, nuxtApp)
	}
})
