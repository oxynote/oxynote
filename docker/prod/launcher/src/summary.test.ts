import { describe, it } from "vitest"
import { featureSummary } from "./summary.js"
import { testConfig } from "./test-helpers.js"

describe("featureSummary", () => {
	it("reports every feature of a bare instance as off", ({ expect }) => {
		expect(
			featureSummary(testConfig({ databaseDsn: undefined }), {
				status: "inactive",
			}),
		).toBe(
			"database embedded, email off, github app off, slack app off, ai assistant off, change detection off",
		)
	})

	it("reports every configured feature as on", ({ expect }) => {
		const config = testConfig({
			smtp: {
				host: "smtp.example.com",
				port: "587",
				username: "",
				password: "",
				tls: "none",
			},
			githubApp: {
				appId: "1",
				appSlug: "oxynote",
				signatureSecret: "secret",
			},
			slackApp: {
				clientId: "id",
				clientSecret: "secret",
				signatureSecret: "secret",
			},
			changeDetection: {
				url: "http://changedetection:5000",
				apiKey: "",
			},
		})

		expect(
			featureSummary(config, {
				status: "active",
				model: "claude-opus-5-5",
			}),
		).toBe(
			"database external, email on, github app on, slack app on, ai assistant on, change detection on",
		)
	})

	it("reports the assistant as on with a weaker model", ({ expect }) => {
		expect(
			featureSummary(testConfig(), {
				status: "active-but-weak",
				model: "qwen3:32b",
			}),
		).toContain("ai assistant on,")
	})

	it("names the model core refused to run the assistant on", ({
		expect,
	}) => {
		expect(
			featureSummary(testConfig(), {
				status: "inactive-too-weak",
				model: "qwen2.5-coder:7b",
			}),
		).toContain(
			"ai assistant off (model qwen2.5-coder:7b is not supported),",
		)
	})

	it("claims nothing about the assistant when core did not answer", ({
		expect,
	}) => {
		expect(featureSummary(testConfig(), undefined)).toContain(
			"ai assistant unknown,",
		)
	})
})
