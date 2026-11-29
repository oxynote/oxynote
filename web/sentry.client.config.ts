import * as Sentry from "@sentry/nuxt"
import { redactBreadcrumb, redactEvent } from "./app/utils/sentry"

// https://docs.sentry.io/platforms/javascript/guides/nuxt/manual-setup/
Sentry.init({
	dsn: useRuntimeConfig().public.sentryDSN,
	release: useRuntimeConfig().public.appVersion || undefined,

	// every category the SDK may attach, stated in full: an omitted field
	// takes a default that collects. Errors and stack traces only, since
	// anything else here would carry document content.
	dataCollection: {
		userInfo: false,
		cookies: false,
		httpHeaders: { request: false, response: false },
		httpBodies: [],
		urlQueryParams: false,
		genAI: { inputs: false, outputs: false },
		databaseQueryData: false,
		stackFrameVariables: false,
	},
	// on "always", a failed fetch's message gets the instance's host
	// appended, and that message is sent as written.
	enhanceFetchErrorMessages: false,
	beforeSend: redactEvent,
	beforeBreadcrumb: redactBreadcrumb,

	// Setting this option to true will print useful information to the console while you're setting up Sentry.
	debug: false,
})
