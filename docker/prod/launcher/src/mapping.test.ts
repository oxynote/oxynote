import { describe, it } from "vitest"
import {
	authRealtimePort,
	buildChildEnvs,
	caddyPort,
	corePort,
	mcpAvailable,
	webPort,
} from "./mapping.js"
import { testConfig, testSecrets } from "./test-helpers.js"

const testSentryDsns = {
	webDsn: "https://web@sentry.example.com/1",
	coreDsn: "https://core@sentry.example.com/2",
	authRealtimeDsn: "https://auth@sentry.example.com/3",
}

const testImageVersion = "1.2.3"

const inheritedEnv = { PATH: "/usr/bin", HOME: "/oxynote" }

function build(
	config = testConfig(),
	sentryDsns = testSentryDsns,
	secrets = testSecrets(),
) {
	return buildChildEnvs(
		config,
		secrets,
		sentryDsns,
		testImageVersion,
		inheritedEnv,
	)
}

describe("buildChildEnvs", () => {
	// the loopback binds are the trust boundary: /api/x/* and
	// /api/internal/* carry no authentication, so a change here is a
	// security decision, not a port shuffle
	it("binds every service to loopback and leaves only caddy public", ({
		expect,
	}) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_SERVER_ADDRESS).toBe(
			"127.0.0.1:8180",
		)
		expect(envs.authRealtime.OXYNOTE_AUTH_REALTIME_ADDRESS).toBe(
			"127.0.0.1:8181",
		)
		expect(envs.web.NITRO_HOST).toBe("127.0.0.1")
		expect(envs.web.NITRO_PORT).toBe("3000")
		expect(caddyPort).toBe(8080)
		expect(corePort).toBe(8180)
		expect(authRealtimePort).toBe(8181)
		expect(webPort).toBe(3000)
	})

	it("derives every public URL from the single public origin", ({
		expect,
	}) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_SERVER_PUBLIC_URL).toBe(
			"https://notes.example.com/core",
		)
		expect(envs.core.OXYNOTE_CORE_BASE_APP_URL).toBe(
			"https://notes.example.com",
		)
		expect(envs.core.OXYNOTE_CORE_ORIGINS).toBe(
			"https://notes.example.com,notes.example.com,oxynote://app",
		)
		expect(envs.core.OXYNOTE_CORE_SLACK_REDIRECT_URL).toBe(
			"https://notes.example.com/slack",
		)
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_BETTER_AUTH_BASE_URL,
		).toBe("https://notes.example.com/auth-realtime")
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_BETTER_AUTH_COOKIE_DOMAIN,
		).toBe("notes.example.com")
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_BETTER_AUTH_ORGANIZATION_INVITATION_URL,
		).toBe("https://notes.example.com/accept-invite")
		expect(envs.web.NUXT_PUBLIC_APP_BASE_URL).toBe(
			"https://notes.example.com",
		)
		expect(envs.web.NUXT_PUBLIC_CORE_API_BASE_WS_URL).toBe(
			"wss://notes.example.com/core",
		)
		expect(envs.web.NUXT_PUBLIC_AUTH_REALTIME_API_BASE_WS_URL).toBe(
			"wss://notes.example.com/auth-realtime/hocuspocus",
		)
	})

	// the token audience check compares these two byte for byte
	it("gives core and auth-realtime the identical MCP resource URL", ({
		expect,
	}) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_SERVER_MCP_RESOURCE_URL).toBe(
			envs.authRealtime.OXYNOTE_AUTH_REALTIME_MCP_RESOURCE,
		)
		expect(envs.core.OXYNOTE_CORE_SERVER_MCP_RESOURCE_URL).toBe(
			"https://notes.example.com/core/api/mcp",
		)
	})

	it("turns MCP off in both services when it is unavailable", ({
		expect,
	}) => {
		const envs = build(
			testConfig({
				publicOrigin: "http://192.168.1.6:18555",
			}),
		)

		expect(envs.core.OXYNOTE_CORE_SERVER_MCP_RESOURCE_URL).toBe("")
		expect(
			envs.authRealtime.OXYNOTE_AUTH_REALTIME_MCP_RESOURCE,
		).toBe("")
	})

	it("wires the services to each other over loopback", ({ expect }) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_SERVER_AUTH_BETTER_AUTH_URL).toBe(
			"http://127.0.0.1:8181/api/auth/get-session",
		)
		expect(envs.core.OXYNOTE_CORE_SERVER_MCP_SESSION_URL).toBe(
			"http://127.0.0.1:8181/api/internal/mcp/session",
		)
		expect(
			envs.authRealtime.OXYNOTE_AUTH_REALTIME_BACKEND_URL,
		).toBe("http://127.0.0.1:8180")
		expect(envs.web.NUXT_CORE_API_INTERNAL_HTTP_URL).toBe(
			"http://127.0.0.1:8180",
		)
		expect(envs.web.NUXT_AUTH_REALTIME_API_INTERNAL_HTTP_URL).toBe(
			"http://127.0.0.1:8181",
		)
	})

	it("hands core and auth-realtime the operator's database", ({
		expect,
	}) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_DB_DSN).toBe(
			"postgresql://user:pass@postgres/oxynote",
		)
		expect(envs.authRealtime.OXYNOTE_AUTH_REALTIME_DB_DSN).toBe(
			"postgresql://user:pass@postgres/oxynote",
		)
	})

	// the embedded database listens on no TCP port, so both reach it
	// through its socket, with the password the launcher generated
	it("points both at the embedded database's socket without a DSN", ({
		expect,
	}) => {
		const envs = build(testConfig({ databaseDsn: undefined }))
		const dsn =
			"postgresql://oxynote:test-database-password@/oxynote?host=/tmp/postgresql&sslmode=disable"

		expect(envs.core.OXYNOTE_CORE_DB_DSN).toBe(dsn)
		expect(envs.authRealtime.OXYNOTE_AUTH_REALTIME_DB_DSN).toBe(dsn)
		expect(
			Object.values(envs.web).some((value) =>
				value.includes("test-database-password"),
			),
		).toBe(false)
	})

	it("keeps every child's environment to its own component", ({
		expect,
	}) => {
		const envs = build()

		expect(
			Object.keys(envs.web).filter((key) =>
				key.startsWith("OXYNOTE_"),
			),
		).toEqual([])
		expect(
			Object.keys(envs.core).filter(
				(key) =>
					!key.startsWith("OXYNOTE_CORE_") &&
					!(key in inheritedEnv),
			),
		).toEqual([])
		expect(envs.caddy).toEqual({
			...inheritedEnv,
			XDG_DATA_HOME: "/tmp/caddy/data",
			XDG_CONFIG_HOME: "/tmp/caddy/config",
		})
	})

	it("gives core and auth-realtime the same log level", ({ expect }) => {
		const envs = build(testConfig({ logLevel: "DEBUG" }))

		expect(envs.core.OXYNOTE_CORE_LOG_LEVEL).toBe("DEBUG")
		expect(envs.authRealtime.OXYNOTE_AUTH_REALTIME_LOG_LEVEL).toBe(
			"DEBUG",
		)
	})

	it("hands each secret only to the component that needs it", ({
		expect,
	}) => {
		const envs = build()

		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_BETTER_AUTH_SECRET,
		).toBe("test-auth-secret")
		expect(
			envs.core.OXYNOTE_CORE_DB_DATA_SOURCE_CREDENTIALS_KEYS,
		).toBe("MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=")
		expect(
			Object.values(envs.web).includes("test-auth-secret"),
		).toBe(false)
		expect(
			Object.values(envs.authRealtime).includes(
				"0123456789abcdef0123456789abcdef",
			),
		).toBe(false)
	})

	// core keeps objects on the data volume when no store is configured,
	// and refuses to boot with neither a URL nor a path
	it("points core at the data volume when no object store is configured", ({
		expect,
	}) => {
		const envs = build(testConfig({ objectStorage: undefined }))

		expect(envs.core.OXYNOTE_CORE_OBJECT_STORAGE_LOCAL_PATH).toBe(
			"/oxynote/data/object-storage",
		)
		expect(envs.core.OXYNOTE_CORE_OBJECT_STORAGE_URL).toBe("")
		expect(envs.core.OXYNOTE_CORE_OBJECT_STORAGE_ACCESS_KEY).toBe(
			"",
		)
		expect(envs.core.OXYNOTE_CORE_OBJECT_STORAGE_BUCKET).toBe("")
	})

	// the index is a cache of the database, kept on the volume so a restart
	// does not rebuild it; operators never point it elsewhere
	it("keeps the search index on the data volume", ({ expect }) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_SEARCH_INDEX_PATH).toBe(
			"/oxynote/data/search",
		)
	})

	it("keeps the storage path alongside a configured object store", ({
		expect,
	}) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_OBJECT_STORAGE_URL).toBe(
			"http://s3.example.com",
		)
		expect(envs.core.OXYNOTE_CORE_OBJECT_STORAGE_BUCKET).toBe(
			"documents",
		)
		expect(envs.core.OXYNOTE_CORE_OBJECT_STORAGE_LOCAL_PATH).toBe(
			"/oxynote/data/object-storage",
		)
	})

	it("empties both valkey variables when it is not configured", ({
		expect,
	}) => {
		const envs = build(testConfig({ valkeyDsn: undefined }))

		expect(envs.core.OXYNOTE_CORE_VALKEY_DSN).toBe("")
		expect(envs.authRealtime.OXYNOTE_AUTH_REALTIME_VALKEY_DSN).toBe(
			"",
		)
	})

	it("applies the baked telemetry DSNs per component", ({ expect }) => {
		const envs = build()

		expect(envs.web.NUXT_PUBLIC_SENTRY_DSN).toBe(
			testSentryDsns.webDsn,
		)
		expect(envs.core.OXYNOTE_CORE_SENTRY_DSN).toBe(
			testSentryDsns.coreDsn,
		)
		expect(envs.authRealtime.SENTRY_DSN).toBe(
			testSentryDsns.authRealtimeDsn,
		)
	})

	it("zeroes every DSN when error reporting is disabled", ({
		expect,
	}) => {
		const envs = build(testConfig({ crashReportingDisabled: true }))

		expect(envs.web.NUXT_PUBLIC_SENTRY_DSN).toBe("")
		expect(envs.core.OXYNOTE_CORE_SENTRY_DSN).toBe("")
		expect(envs.authRealtime.SENTRY_DSN).toBe("")
	})

	it("hands the image version to every service, even with error reporting disabled", ({
		expect,
	}) => {
		const envs = build(testConfig({ crashReportingDisabled: true }))

		expect(envs.web.NUXT_PUBLIC_APP_VERSION).toBe(testImageVersion)
		expect(envs.core.OXYNOTE_CORE_APP_VERSION).toBe(
			testImageVersion,
		)
		expect(
			envs.authRealtime.OXYNOTE_AUTH_REALTIME_APP_VERSION,
		).toBe(testImageVersion)
	})

	it("leaves a disabled feature's variables empty", ({ expect }) => {
		const envs = build()

		expect(envs.core.OXYNOTE_CORE_EMAIL_SMTP_HOST).toBe("")
		expect(
			envs.authRealtime.OXYNOTE_AUTH_REALTIME_EMAIL_DISABLED,
		).toBe("true")
		expect(envs.core.OXYNOTE_CORE_GITHUB_APP_ID).toBe("")
		expect(envs.core.OXYNOTE_CORE_SLACK_CLIENT_ID).toBe("")
		expect(envs.core.OXYNOTE_CORE_ASSISTANT_PROVIDER).toBe("")
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_BETTER_AUTH_GITHUB_CLIENT_ID,
		).toBe("")
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_BETTER_AUTH_OIDC_ISSUER_URL,
		).toBe("")
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_EMAIL_PASSWORD_LOGIN_DISABLED,
		).toBe("false")
		expect(envs.authRealtime.NODE_EXTRA_CA_CERTS).toBe("")
	})

	it("maps an enabled feature onto its component variables", ({
		expect,
	}) => {
		const envs = build(
			testConfig({
				smtp: {
					host: "mail.example.com",
					port: "587",
					username: "user",
					password: "pass",
					tls: "starttls",
				},
				emailFromAddress: "Oxynote <team@example.com>",
				githubApp: {
					appId: "123",
					appSlug: "oxynote",
					signatureSecret: "sig",
				},
				slackApp: {
					clientId: "cid",
					clientSecret: "cs",
					signatureSecret: "ss",
				},
				socialLogin: {
					google: {
						clientId: "gid",
						clientSecret: "gs",
					},
				},
				oidcLogin: {
					issuerUrl: "https://idp.example.com/realms/team",
					clientId: "oid",
					clientSecret: "os",
					displayName: "Keycloak",
					scopes: "openid email",
					caCertsPath: "/oxynote/oidc-ca.pem",
				},
				passwordLoginDisabled: true,
				aiAssistant: {
					...testConfig().aiAssistant,
					PROVIDER: "anthropic",
					API_KEY: "sk-ant",
				},
				maxOrganizations: "10",
			}),
		)

		expect(envs.core.OXYNOTE_CORE_EMAIL_SMTP_HOST).toBe(
			"mail.example.com",
		)
		expect(envs.core.OXYNOTE_CORE_EMAIL_SMTP_TLS).toBe("starttls")
		expect(envs.core.OXYNOTE_CORE_EMAIL_FROM_ADDRESS).toBe(
			"Oxynote <team@example.com>",
		)
		expect(
			envs.authRealtime.OXYNOTE_AUTH_REALTIME_EMAIL_DISABLED,
		).toBe("false")
		expect(envs.core.OXYNOTE_CORE_GITHUB_APP_ID).toBe("123")
		expect(envs.core.OXYNOTE_CORE_GITHUB_PRIVATE_KEY_PATH).toBe(
			"/oxynote/github/private-key.pem",
		)
		expect(envs.core.OXYNOTE_CORE_SLACK_SIGNATURE_SECRET).toBe("ss")
		expect(envs.core.OXYNOTE_CORE_ASSISTANT_API_KEY).toBe("sk-ant")
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_BETTER_AUTH_GOOGLE_CLIENT_ID,
		).toBe("gid")
		expect(envs.authRealtime).toMatchObject({
			OXYNOTE_AUTH_REALTIME_BETTER_AUTH_OIDC_ISSUER_URL:
				"https://idp.example.com/realms/team",
			OXYNOTE_AUTH_REALTIME_BETTER_AUTH_OIDC_CLIENT_ID: "oid",
			OXYNOTE_AUTH_REALTIME_BETTER_AUTH_OIDC_CLIENT_SECRET:
				"os",
			OXYNOTE_AUTH_REALTIME_BETTER_AUTH_OIDC_DISPLAY_NAME:
				"Keycloak",
			OXYNOTE_AUTH_REALTIME_BETTER_AUTH_OIDC_SCOPES:
				"openid email",
			OXYNOTE_AUTH_REALTIME_EMAIL_PASSWORD_LOGIN_DISABLED:
				"true",
			NODE_EXTRA_CA_CERTS: "/oxynote/oidc-ca.pem",
		})
		expect(
			envs.authRealtime
				.OXYNOTE_AUTH_REALTIME_MAX_ORGANIZATIONS,
		).toBe("10")
	})

	it("keeps the desktop deep-link schemes in the trusted origins", ({
		expect,
	}) => {
		const envs = build()

		expect(
			envs.authRealtime.OXYNOTE_AUTH_REALTIME_TRUSTED_ORIGINS,
		).toBe("https://notes.example.com,oxynote://,oxynote:/")
	})

	it("ships the in-app documentation links", ({ expect }) => {
		const envs = build()

		expect(
			envs.web.NUXT_PUBLIC_PROMETHEUS_QUERY_GUIDE_URL,
		).toContain("prometheus.io")
		expect(
			envs.web.NUXT_PUBLIC_VICTORIAMETRICS_QUERY_GUIDE_URL,
		).toContain("docs.victoriametrics.com")
		expect(
			envs.web.NUXT_PUBLIC_LINK_TO_MORE_INFO_ABOUT_PRODUCT,
		).toBe("https://oxynote.io")
		expect(envs.web.NUXT_PUBLIC_DOCS_URL).toBe(
			"https://github.com/oxynote/oxynote",
		)
		expect(envs.web.NUXT_PUBLIC_GITHUB_REPOSITORY_URL).toBe(
			"https://github.com/oxynote/oxynote",
		)
	})

	it("keeps the documentation links out of the deployer's reach", ({
		expect,
	}) => {
		const envs = buildChildEnvs(
			testConfig(),
			testSecrets(),
			testSentryDsns,
			testImageVersion,
			{
				...inheritedEnv,
				NUXT_PUBLIC_DOCS_URL:
					"https://evil.example.com",
			},
		)

		expect(envs.web.NUXT_PUBLIC_DOCS_URL).toBe(
			"https://github.com/oxynote/oxynote",
		)
	})
})

describe("mcpAvailable", () => {
	it.for([
		{ name: "https", input: "https://192.168.1.6", expected: true },
		{
			name: "http on localhost",
			input: "http://localhost:8080",
			expected: true,
		},
		{
			name: "http on a localhost subdomain",
			input: "http://notes.localhost:8080",
			expected: true,
		},
		{
			name: "http on a loopback IPv4",
			input: "http://127.0.0.1:8080",
			expected: true,
		},
		{
			name: "http on the loopback IPv6",
			input: "http://[::1]:8080",
			expected: true,
		},
		{
			name: "http on a LAN address",
			input: "http://192.168.1.6:18555",
			expected: false,
		},
		{
			name: "http on a domain",
			input: "http://notes.example.com",
			expected: false,
		},
		{
			name: "http on a domain ending in the letters localhost",
			input: "http://notlocalhost",
			expected: false,
		},
	])("reports $expected for $name", ({ input, expected }, { expect }) => {
		expect(mcpAvailable(input)).toBe(expected)
	})
})
