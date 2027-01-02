import { enableAutoUnmount, type DOMWrapper } from "@vue/test-utils"
import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	mockEndpoint,
} from "~/composables/api/test-helpers"
import DataSourceUpsertAction from "./DataSourceUpsertAction.vue"
import {
	at,
	findButtonByText,
	menuItem,
	clearTeleportedOverlays,
	mountWithFrozenClock,
	raisedToasts,
	refuseForRole,
	settleActionSubmit,
	t,
} from "../../test-helpers"

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

const EXISTING: DataSource = {
	id: "ds1".padEnd(20, "0"),
	name: "Prod metrics",
	type: DataSourceType.Prometheus,
	url: "http://prometheus.test",
	settings: {},
	status: DataSourceStatus.Success,
	createdAt: "2026-01-01T00:00:00Z",
	updatedAt: null,
}

const EXISTING_WITH_LOGIN: DataSource = {
	...EXISTING,
	credentials: {
		kind: "basic",
		configured: { username: true, password: true },
	},
}

const EXISTING_WITH_CA: DataSource = {
	...EXISTING,
	credentials: { kind: "basic", configured: { caCertificate: true } },
}

const EXISTING_WITH_TOKEN: DataSource = {
	...EXISTING,
	credentials: { kind: "token", configured: { token: true } },
}

const EXISTING_WITH_LOGIN_AND_CA: DataSource = {
	...EXISTING,
	credentials: {
		kind: "basic",
		configured: { username: true, password: true, caCertificate: true },
	},
}

const EXISTING_OPENSEARCH: DataSource = {
	...EXISTING,
	name: "Prod logs",
	type: DataSourceType.OpenSearch,
	url: "https://logs.test",
	settings: { index: "logs-*", timeField: "ts" },
}

const LUCENE_TYPES = [DataSourceType.OpenSearch, DataSourceType.Elasticsearch]
const UPSERT = "settings.action-modals.data-source-upsert"

const CA_CERTIFICATE =
	"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"

function mountAction(props: Record<string, unknown>) {
	return mountWithFrozenClock(DataSourceUpsertAction, { props: props })
}

// name, url, username, password — in template order — and the CA
// certificate, the only textarea
function fields(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	const inputs = wrapper.findAll("input")

	return {
		name: at(inputs, 0),
		url: at(inputs, 1),
		username: at(inputs, 2),
		password: at(inputs, 3),
		caCertificate: wrapper.get("textarea"),
	}
}

// name, url and token, in template order, once the token kind is picked
function tokenFields(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	const inputs = wrapper.findAll("input")

	return {
		name: at(inputs, 0),
		url: at(inputs, 1),
		token: at(inputs, 2),
		caCertificate: wrapper.get("textarea"),
	}
}

// name, url, index, username and password, in template order, then the
// time, message and level fields of the advanced section
function openSearchFields(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	const inputs = wrapper.findAll("input")

	return {
		name: at(inputs, 0),
		url: at(inputs, 1),
		index: at(inputs, 2),
		username: at(inputs, 3),
		timeField: at(inputs, 5),
		messageField: at(inputs, 6),
		levelField: at(inputs, 7),
	}
}

function kindTrigger(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	return wrapper.get("[data-slot='dropdown-menu-trigger']")
}

// reka opens a dropdown on the pointerdown and click a user's click sends
async function openKindMenu(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	await kindTrigger(wrapper).trigger("pointerdown", { button: 0 })
	await kindTrigger(wrapper).trigger("click")
	await nextTick()
}

async function pickKind(
	wrapper: Awaited<ReturnType<typeof mountAction>>,
	kind: DataSourceCredentialsKind,
) {
	await openKindMenu(wrapper)
	menuItem(kindTitle(kind)).click()
	await nextTick()
}

function kindMenuItems(): HTMLElement[] {
	return Array.from(
		document.body.querySelectorAll<HTMLElement>("[role^='menuitem']"),
	)
}

function kindTitle(kind: DataSourceCredentialsKind) {
	return t(`${UPSERT}.auth-kind-field.${kind}.title`)
}

async function submit(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	await wrapper.get("form").trigger("submit")
	await settleActionSubmit()
}

// showToastMessage hands vue-sonner a render function, so the toast's own
// props only exist once that is called
function renderToastProps(render: unknown) {
	if (typeof render !== "function") {
		throw new Error("toast.custom was not called with a render function")
	}

	return (render as () => { props: { description?: string } })().props
}

function statusError(status: DataSourceStatus) {
	return (_call: unknown, event: Parameters<typeof setResponseStatus>[0]) => {
		setResponseStatus(event, 400)

		return { code: `data_source.${status}` }
	}
}

// the query cache and the vue-sonner module mock are app-wide singletons
// every mount in the file shares, and the submit flow is driven by the
// global fake timers
describe("<DataSourceUpsertAction>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		clearQueryCache()
		vi.mocked(toast.custom).mockReset()
		mockEndpoint("GET", "/api/data-sources", () => [])
	})

	afterEach(disposeMockEndpoints)

	describe("connecting a new data source", { concurrent: false }, () => {
		it("describes the data source being connected", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})

			expect(wrapper.text()).toContain("Connect a new Prometheus server")
		})

		it("describes a loki data source being connected", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Loki,
			})

			expect(wrapper.text()).toContain(t(`${UPSERT}.description.creation.loki`))
			expect(fields(wrapper).url.attributes("placeholder")).toBe(
				t(`${UPSERT}.url-field.loki.placeholder`),
			)
		})

		it("starts with empty fields", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})

			expect(fields(wrapper).name.element.value).toBe("")
			expect(fields(wrapper).url.element.value).toBe("")
		})

		it("sends the filled-in data source to the server", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("http://prometheus.test")
			await fields(wrapper).username.setValue("reader")
			await fields(wrapper).password.setValue("secret")
			await submit(wrapper)

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({
				type: DataSourceType.Prometheus,
				name: "Prod metrics",
				url: "http://prometheus.test",
				credentials: { kind: "basic", username: "reader", password: "secret" },
			})
		})

		it("sends a loki data source with its credentials and CA certificate", async ({
			expect,
		}) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Loki,
			})
			await fields(wrapper).name.setValue("Prod logs")
			await fields(wrapper).url.setValue("https://loki.test")
			await fields(wrapper).username.setValue("reader")
			await fields(wrapper).password.setValue("secret")
			await fields(wrapper).caCertificate.setValue(CA_CERTIFICATE)
			await submit(wrapper)

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({
				type: DataSourceType.Loki,
				name: "Prod logs",
				url: "https://loki.test",
				credentials: {
					kind: "basic",
					username: "reader",
					password: "secret",
					caCertificate: CA_CERTIFICATE,
				},
			})
		})

		it("sends empty credentials when none were given", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("http://prometheus.test")
			await submit(wrapper)

			expect(calls[0]?.body).toMatchObject({
				credentials: { username: "", password: "" },
			})
		})

		it("sends no settings for another type", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Loki,
			})
			await fields(wrapper).name.setValue("Prod logs")
			await fields(wrapper).url.setValue("https://loki.test")
			await submit(wrapper)

			expect(calls[0]?.body).not.toHaveProperty("settings")
		})

		it("offers no CA certificate reset", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})

			expect(resetButtons(wrapper)).toHaveLength(0)
		})

		it("sends a CA certificate with the credentials", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("https://prometheus.test")
			await fields(wrapper).caCertificate.setValue(CA_CERTIFICATE)
			await submit(wrapper)

			expect(calls[0]?.body).toMatchObject({
				credentials: {
					username: "",
					password: "",
					caCertificate: CA_CERTIFICATE,
				},
			})
		})

		it("confirms and closes once the data source is connected", async ({
			expect,
		}) => {
			mockEndpoint("POST", "/api/data-sources", () => ({ id: EXISTING.id }))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("http://prometheus.test")
			await submit(wrapper)

			expect(toast.custom).toHaveBeenCalledTimes(1)
			expect(wrapper.emitted("close")).toHaveLength(1)
		})

		it("rejects a url that is not a url", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("not-a-url")
			await submit(wrapper)

			expect(calls).toHaveLength(0)
			expect(wrapper.emitted("close")).toBeUndefined()
		})

		it("rejects an empty nickname", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).url.setValue("http://prometheus.test")
			await submit(wrapper)

			expect(calls).toHaveLength(0)
		})

		it.for([
			DataSourceStatus.Unauthorized,
			DataSourceStatus.Unreachable,
			DataSourceStatus.VersionNotSupported,
			DataSourceStatus.NotReadOnly,
		])(
			"explains a %s rejection from the server",
			async (status, { expect }) => {
				mockEndpoint("POST", "/api/data-sources", statusError(status))
				const wrapper = await mountAction({
					creationType: DataSourceType.Prometheus,
				})
				await fields(wrapper).name.setValue("Prod metrics")
				await fields(wrapper).url.setValue("http://prometheus.test")

				await submit(wrapper)

				const rendered = vi
					.mocked(toast.custom)
					.mock.calls.map((call) => renderToastProps(call[0]))

				expect(rendered[0]?.description).toBe(
					t(
						`settings.action-modals.data-source-upsert.error-message.status.${status}.description`,
					),
				)
				expect(wrapper.emitted("close")).toBeUndefined()
			},
		)

		it("falls back to a generic warning for an unrecognised failure", async ({
			expect,
		}) => {
			mockEndpoint("POST", "/api/data-sources", () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("http://prometheus.test")
			await submit(wrapper)

			expect(toast.custom).toHaveBeenCalledTimes(1)
			expect(wrapper.emitted("close")).toBeUndefined()
		})

		it("shows only the access denied toast for a refused creation", async ({
			expect,
		}) => {
			mockEndpoint("POST", "/api/data-sources", (_call, event) =>
				refuseForRole(event),
			)
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("http://prometheus.test")
			await submit(wrapper)

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("general.errors.role-not-allowed") },
			])
			expect(wrapper.emitted("close")).toBeUndefined()
		})

		it("closes without connecting anything when cancelled", async ({
			expect,
		}) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await findButtonByText(
				wrapper,
				t("settings.action-modals.data-source-upsert.cancel-button"),
			).trigger("click")

			expect(calls).toHaveLength(0)
			expect(wrapper.emitted("close")).toHaveLength(1)
		})
	})

	describe("updating a data source", { concurrent: false }, () => {
		it("describes the data source being updated", async ({ expect }) => {
			const wrapper = await mountAction({ updateTarget: EXISTING })

			expect(wrapper.text()).toContain("Update the settings of your Prometheus")
		})

		it("describes a loki data source being updated", async ({ expect }) => {
			const wrapper = await mountAction({
				updateTarget: { ...EXISTING, type: DataSourceType.Loki },
			})

			expect(wrapper.text()).toContain(t(`${UPSERT}.description.update.loki`))
		})

		it("starts from the data source's current values", async ({ expect }) => {
			const wrapper = await mountAction({ updateTarget: EXISTING })

			expect(fields(wrapper).name.element.value).toBe("Prod metrics")
			expect(fields(wrapper).url.element.value).toBe("http://prometheus.test")
		})

		it("locks the stored credentials until they are reset", async ({
			expect,
		}) => {
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_LOGIN })

			for (const field of [
				fields(wrapper).username,
				fields(wrapper).password,
			]) {
				expect(field.attributes("disabled")).toBeDefined()
				expect(field.attributes("placeholder")).toBe(
					t(`${UPSERT}.hidden-placeholder`),
				)
			}

			// no CA certificate is stored, so there is none to lock
			expect(fields(wrapper).caCertificate.attributes("placeholder")).toBe(
				t(`${UPSERT}.creds-ca-field.placeholder`),
			)
			expect(
				fields(wrapper).caCertificate.attributes("disabled"),
			).toBeUndefined()
			expect(resetButtons(wrapper)).toHaveLength(2)
			expect(wrapper.text()).not.toContain(
				t(`${UPSERT}.url-field.credentials-reset`),
			)
		})

		it("clears a stored password after a reset", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_LOGIN })
			await at(resetButtons(wrapper), 1).trigger("click")
			await submit(wrapper)

			expect(fields(wrapper).password.attributes("disabled")).toBeUndefined()
			expect(fields(wrapper).username.attributes("disabled")).toBeDefined()
			expect(calls[0]?.body).toEqual({
				credentials: { kind: "basic", password: "" },
			})
		})

		it("replaces a stored username after a reset", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_LOGIN })
			await at(resetButtons(wrapper), 0).trigger("click")
			await fields(wrapper).username.setValue("reader")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				credentials: { kind: "basic", username: "reader" },
			})
		})

		it("warns that a new url clears the stored credentials", async ({
			expect,
		}) => {
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_LOGIN })
			await fields(wrapper).url.setValue("http://other.test")

			expect(wrapper.text()).toContain(
				t(`${UPSERT}.url-field.credentials-reset`),
			)
			expect(fields(wrapper).username.attributes("disabled")).toBeUndefined()
			expect(fields(wrapper).username.attributes("placeholder")).toBe(
				t(`${UPSERT}.creds-username-field.prometheus.placeholder`),
			)
			expect(resetButtons(wrapper)).toHaveLength(0)
		})

		it("sends only the fields that actually changed", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).name.setValue("Staging metrics")
			await submit(wrapper)

			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({ name: "Staging metrics" })
		})

		it("sends new credentials on their own", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).password.setValue("new-secret")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				credentials: { kind: "basic", password: "new-secret" },
			})
		})

		it("sends a new CA certificate on its own", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).caCertificate.setValue(CA_CERTIFICATE)
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				credentials: { kind: "basic", caCertificate: CA_CERTIFICATE },
			})
		})

		it("locks a stored CA certificate until it is reset", async ({
			expect,
		}) => {
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_CA })

			expect(fields(wrapper).caCertificate.attributes("disabled")).toBeDefined()
			expect(fields(wrapper).caCertificate.attributes("placeholder")).toBe(
				t(`${UPSERT}.hidden-placeholder`),
			)
			expect(resetButtons(wrapper)).toHaveLength(1)
		})

		it("clears the stored CA certificate after a reset", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_CA })
			await at(resetButtons(wrapper), 0).trigger("click")
			await submit(wrapper)

			expect(
				fields(wrapper).caCertificate.attributes("disabled"),
			).toBeUndefined()
			expect(resetButtons(wrapper)).toHaveLength(0)
			expect(calls[0]?.body).toEqual({
				credentials: { kind: "basic", caCertificate: "" },
			})
		})

		it("replaces the stored CA certificate after a reset", async ({
			expect,
		}) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_CA })
			await at(resetButtons(wrapper), 0).trigger("click")
			await fields(wrapper).caCertificate.setValue(CA_CERTIFICATE)
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				credentials: { kind: "basic", caCertificate: CA_CERTIFICATE },
			})
		})

		it("unlocks the CA certificate when the url changes", async ({
			expect,
		}) => {
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_CA })
			await fields(wrapper).url.setValue("http://other.test")

			expect(
				fields(wrapper).caCertificate.attributes("disabled"),
			).toBeUndefined()
			expect(fields(wrapper).caCertificate.attributes("placeholder")).toBe(
				t(`${UPSERT}.creds-ca-field.placeholder`),
			)
			expect(resetButtons(wrapper)).toHaveLength(0)
		})

		it("sends the credentials typed with a new url", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).url.setValue("http://other.test")
			await fields(wrapper).password.setValue("new-secret")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				url: "http://other.test",
				credentials: { kind: "basic", password: "new-secret" },
			})
		})

		it("closes without a request when nothing changed", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await submit(wrapper)

			expect(calls).toHaveLength(0)
			expect(wrapper.emitted("close")).toHaveLength(1)
		})

		it("confirms and closes once the data source is updated", async ({
			expect,
		}) => {
			mockEndpoint("PUT", `/api/data-sources/${EXISTING.id}`, () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).name.setValue("Staging metrics")
			await submit(wrapper)

			expect(toast.custom).toHaveBeenCalledTimes(1)
			expect(wrapper.emitted("close")).toHaveLength(1)
		})

		it("explains a rejection from the server", async ({ expect }) => {
			mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				statusError(DataSourceStatus.Unreachable),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).name.setValue("Staging metrics")
			await submit(wrapper)

			expect(toast.custom).toHaveBeenCalledTimes(1)
			expect(wrapper.emitted("close")).toBeUndefined()
		})

		it("falls back to a generic warning for an unrecognised failure", async ({
			expect,
		}) => {
			mockEndpoint("PUT", `/api/data-sources/${EXISTING.id}`, () => {
				throw createError({ status: 500 })
			})
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).name.setValue("Staging metrics")
			await submit(wrapper)

			expect(toast.custom).toHaveBeenCalledTimes(1)
			expect(wrapper.emitted("close")).toBeUndefined()
		})

		it("shows only the access denied toast for a refused update", async ({
			expect,
		}) => {
			mockEndpoint("PUT", `/api/data-sources/${EXISTING.id}`, (_call, event) =>
				refuseForRole(event),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING })
			await fields(wrapper).name.setValue("Staging metrics")
			await submit(wrapper)

			expect(raisedToasts()).toMatchObject([
				{ type: "error", title: t("general.errors.role-not-allowed") },
			])
			expect(wrapper.emitted("close")).toBeUndefined()
		})
	})

	describe("authentication kind", { concurrent: false }, () => {
		beforeEach(clearTeleportedOverlays)

		it.for([
			DataSourceType.Prometheus,
			DataSourceType.VictoriaMetrics,
			DataSourceType.Loki,
			DataSourceType.VictoriaLogs,
			DataSourceType.OpenSearch,
			DataSourceType.Elasticsearch,
		])(
			"offers a %s data source a token, starting on username and password",
			async (type, { expect }) => {
				const wrapper = await mountAction({ creationType: type })

				expect(wrapper.text()).toContain(t(`${UPSERT}.auth-kind-field.label`))
				expect(kindTrigger(wrapper).text()).toBe(kindTitle("basic"))
				expect(
					kindTrigger(wrapper)
						.attributes("aria-labelledby")
						?.split(" ")
						.map((id) => wrapper.get(`[id="${id}"]`).text()),
				).toEqual([t(`${UPSERT}.auth-kind-field.label`), kindTitle("basic")])
				expect(fields(wrapper).username.exists()).toBe(true)
			},
		)

		it("offers both kinds with their descriptions, the current one checked", async ({
			expect,
		}) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await openKindMenu(wrapper)
			const items = kindMenuItems()

			expect(
				items.map((item) =>
					Array.from(item.querySelectorAll(":scope > div > div"), (line) =>
						line.textContent.trim(),
					),
				),
			).toEqual([
				[kindTitle("basic"), t(`${UPSERT}.auth-kind-field.basic.description`)],
				[kindTitle("token"), t(`${UPSERT}.auth-kind-field.token.description`)],
			])
			expect(
				items.map(
					(item) => item.querySelector('[class~="i-lucide:check"]') !== null,
				),
			).toEqual([true, false])
		})

		it("keeps typed credentials when the kind is switched and back", async ({
			expect,
		}) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).username.setValue("reader")
			await pickKind(wrapper, "token")
			await tokenFields(wrapper).token.setValue("secret")
			await pickKind(wrapper, "basic")

			expect((fields(wrapper).username.element as HTMLInputElement).value).toBe(
				"reader",
			)

			await pickKind(wrapper, "token")

			expect(
				(tokenFields(wrapper).token.element as HTMLInputElement).value,
			).toBe("secret")
		})

		it("saves with a token when the hidden username is too long", async ({
			expect,
		}) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).username.setValue("u".repeat(129))
			await pickKind(wrapper, "token")
			await tokenFields(wrapper).name.setValue("Prod metrics")
			await tokenFields(wrapper).url.setValue("http://prometheus.test")
			await tokenFields(wrapper).token.setValue("secret")
			await submit(wrapper)

			expect(calls[0]?.body).toMatchObject({
				credentials: { kind: "token", token: "secret" },
			})
		})

		it.for([
			DataSourceType.PostgreSQL,
			DataSourceType.Supabase,
			DataSourceType.MySQL,
			DataSourceType.MariaDB,
		])("offers a %s data source no token", async (type, { expect }) => {
			const wrapper = await mountAction({ creationType: type })

			expect(wrapper.text()).not.toContain(t(`${UPSERT}.auth-kind-field.label`))
			expect(wrapper.find("[data-slot='dropdown-menu-trigger']").exists()).toBe(
				false,
			)
		})

		it("sends basic credentials for a sql data source", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.PostgreSQL,
			})
			await fields(wrapper).name.setValue("Prod db")
			await fields(wrapper).url.setValue("postgresql://db.test:5432/main")
			await fields(wrapper).username.setValue("reader")
			await submit(wrapper)

			expect(calls[0]?.body).toMatchObject({
				credentials: { kind: "basic", username: "reader", password: "" },
			})
		})

		it("sends a token in place of a username and password", async ({
			expect,
		}) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Loki,
			})
			await pickKind(wrapper, "token")
			await tokenFields(wrapper).name.setValue("Prod logs")
			await tokenFields(wrapper).url.setValue("https://loki.test")
			await tokenFields(wrapper).token.setValue("secret")
			await tokenFields(wrapper).caCertificate.setValue(CA_CERTIFICATE)
			await submit(wrapper)

			expect(kindTrigger(wrapper).text()).toBe(kindTitle("token"))
			expect(tokenFields(wrapper).token.attributes("type")).toBe("password")
			expect(calls[0]?.body).toEqual({
				type: DataSourceType.Loki,
				name: "Prod logs",
				url: "https://loki.test",
				credentials: {
					kind: "token",
					token: "secret",
					caCertificate: CA_CERTIFICATE,
				},
			})
		})

		it("keeps the authentication kind while the submit is in flight", async ({
			expect,
		}) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("http://prometheus.test")
			await fields(wrapper).username.setValue("reader")

			await wrapper.get("form").trigger("submit")
			// validation has run and the submit waits out its spinner delay
			await vi.advanceTimersByTimeAsync(100)

			expect(kindTrigger(wrapper).attributes("disabled")).toBeDefined()

			await openKindMenu(wrapper)

			expect(kindMenuItems()).toHaveLength(0)

			await settleActionSubmit()

			expect(calls[0]?.body).toMatchObject({
				credentials: { kind: "basic", username: "reader" },
			})
		})

		it("rejects an empty token", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await pickKind(wrapper, "token")
			await tokenFields(wrapper).name.setValue("Prod metrics")
			await tokenFields(wrapper).url.setValue("http://prometheus.test")
			await submit(wrapper)

			expect(calls).toHaveLength(0)
			expect(wrapper.text()).toContain(
				t(`${UPSERT}.creds-token-field.required`),
			)
		})

		it("explains how the token is sent", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await pickKind(wrapper, "token")
			await openPopover(at(helpButtons(wrapper), 0))

			expect(document.body.textContent).toContain(
				t(`${UPSERT}.creds-token-field.help`),
			)
		})

		it("opens on a stored token, locked until it is reset", async ({
			expect,
		}) => {
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_TOKEN })

			expect(kindTrigger(wrapper).text()).toBe(kindTitle("token"))
			expect(tokenFields(wrapper).token.attributes("disabled")).toBeDefined()
			expect(tokenFields(wrapper).token.attributes("placeholder")).toBe(
				t(`${UPSERT}.hidden-placeholder`),
			)
			expect(resetButtons(wrapper)).toHaveLength(1)
		})

		it("keeps a stored token when only the name changes", async ({
			expect,
		}) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_TOKEN })
			await tokenFields(wrapper).name.setValue("Staging metrics")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({ name: "Staging metrics" })
		})

		it("replaces a stored token after a reset", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_TOKEN })
			await at(resetButtons(wrapper), 0).trigger("click")
			await tokenFields(wrapper).token.setValue("rotated")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				credentials: { kind: "token", token: "rotated" },
			})
		})

		it("switches a stored login to a token, keeping the CA certificate", async ({
			expect,
		}) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({
				updateTarget: EXISTING_WITH_LOGIN_AND_CA,
			})
			await pickKind(wrapper, "token")

			expect(tokenFields(wrapper).token.attributes("disabled")).toBeUndefined()
			expect(
				tokenFields(wrapper).caCertificate.attributes("disabled"),
			).toBeDefined()

			await tokenFields(wrapper).token.setValue("secret")

			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				credentials: { kind: "token", token: "secret" },
			})
		})

		it("switches a stored token to username and password", async ({
			expect,
		}) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_TOKEN })
			await pickKind(wrapper, "basic")
			await fields(wrapper).username.setValue("reader")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				credentials: { kind: "basic", username: "reader" },
			})
		})

		it("sends the token kind with a new url", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_TOKEN })
			await tokenFields(wrapper).url.setValue("http://other.test")
			await tokenFields(wrapper).token.setValue("secret")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				url: "http://other.test",
				credentials: { kind: "token", token: "secret" },
			})
		})
	})

	describe("labels", { concurrent: false }, () => {
		it.for(
			Object.values(DataSourceType).filter(
				(type) => !isDataSourceElasticsearchBased(type),
			),
		)("labels the %s fields plainly", async (type, { expect }) => {
			const wrapper = await mountAction({ creationType: type })
			const labels = wrapper.findAll("label").map((l) => l.text())

			expect(labels).toEqual([
				"Name",
				"URL",
				expect.stringMatching(/^Username/),
				expect.stringMatching(/^Password/),
				expect.stringMatching(/^Trusted certificate/),
			])
		})

		it("labels the token field plainly", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await pickKind(wrapper, "token")

			expect(wrapper.findAll("label").map((l) => l.text())).toEqual([
				"Name",
				"URL",
				"Token",
				expect.stringMatching(/^Trusted certificate/),
			])
		})
	})

	describe.for(LUCENE_TYPES)("%s", { concurrent: false }, (type) => {
		beforeEach(clearTeleportedOverlays)

		it("labels the index after the url and its fields under advanced", async ({
			expect,
		}) => {
			const wrapper = await mountAction({ creationType: type })
			const advanced = wrapper.get("[data-slot='collapsible-content']")

			expect(
				wrapper
					.findAll("label")
					.filter((l) => !advanced.element.contains(l.element))
					.map((l) => l.text()),
			).toEqual([
				t(`${UPSERT}.name-field.${type}.label`),
				t(`${UPSERT}.url-field.${type}.label`),
				t(`${UPSERT}.opensearch-index-field.label`),
				expect.stringContaining(
					t(`${UPSERT}.creds-username-field.${type}.label`),
				),
				expect.stringContaining(
					t(`${UPSERT}.creds-password-field.${type}.label`),
				),
			])
			expect(advanced.findAll("label").map((l) => l.text())).toEqual([
				expect.stringContaining(t(`${UPSERT}.opensearch-time-field.label`)),
				expect.stringContaining(t(`${UPSERT}.opensearch-message-field.label`)),
				expect.stringContaining(t(`${UPSERT}.opensearch-level-field.label`)),
				expect.stringContaining(t(`${UPSERT}.creds-ca-field.label`)),
			])
		})

		it("sends the index and its fields with a new data source", async ({
			expect,
		}) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({ creationType: type })
			await openSearchFields(wrapper).name.setValue("Prod logs")
			await openSearchFields(wrapper).url.setValue("https://logs.test")
			await openSearchFields(wrapper).index.setValue("logs-*")
			await openSearchFields(wrapper).levelField.setValue("log.level")
			await openSearchFields(wrapper).username.setValue("reader")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				type: type,
				name: "Prod logs",
				url: "https://logs.test",
				settings: {
					index: "logs-*",
					timeField: "",
					messageField: "",
					levelField: "log.level",
				},
				credentials: { kind: "basic", username: "reader", password: "" },
			})
		})

		it("rejects an empty index", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({ creationType: type })
			await openSearchFields(wrapper).name.setValue("Prod logs")
			await openSearchFields(wrapper).url.setValue("https://logs.test")
			await submit(wrapper)

			expect(calls).toHaveLength(0)
			expect(wrapper.text()).toContain(
				t(`${UPSERT}.opensearch-index-field.required`),
			)
		})

		it("starts from the stored settings", async ({ expect }) => {
			const wrapper = await mountAction({
				updateTarget: { ...EXISTING_OPENSEARCH, type: type },
			})

			expect(openSearchFields(wrapper).index.element.value).toBe("logs-*")
			expect(openSearchFields(wrapper).timeField.element.value).toBe("ts")
			expect(openSearchFields(wrapper).messageField.element.value).toBe("")
		})

		it("sends every setting when one of them changed", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({
				updateTarget: { ...EXISTING_OPENSEARCH, type: type },
			})
			await openSearchFields(wrapper).messageField.setValue("body")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({
				settings: {
					index: "logs-*",
					timeField: "ts",
					messageField: "body",
					levelField: "",
				},
			})
		})

		it("sends no settings when only the name changed", async ({ expect }) => {
			const calls = mockEndpoint(
				"PUT",
				`/api/data-sources/${EXISTING.id}`,
				() => ({ id: EXISTING.id }),
			)
			const wrapper = await mountAction({
				updateTarget: { ...EXISTING_OPENSEARCH, type: type },
			})
			await openSearchFields(wrapper).name.setValue("Staging logs")
			await submit(wrapper)

			expect(calls[0]?.body).toEqual({ name: "Staging logs" })
		})

		it("describes the token as an API key", async ({ expect }) => {
			const wrapper = await mountAction({ creationType: type })
			await openKindMenu(wrapper)

			expect(at(kindMenuItems(), 1).textContent).toContain(
				t(`${UPSERT}.auth-kind-field.token.api-key-description`),
			)
		})

		it("explains that the token is sent as an API key", async ({ expect }) => {
			const wrapper = await mountAction({ creationType: type })
			await pickKind(wrapper, "token")
			// the index comes first, then the token
			await openPopover(at(helpButtons(wrapper), 1))

			expect(document.body.textContent).toContain(
				t(`${UPSERT}.creds-token-field.api-key-help.${type}`),
			)
			// the elasticsearch help holds the whole opensearch one, so only
			// this direction can be checked
			expect(
				document.body.textContent.includes(
					t(`${UPSERT}.creds-token-field.api-key-help.elasticsearch`),
				),
			).toBe(type === DataSourceType.Elasticsearch)
		})
	})

	describe("read-only warning", { concurrent: false }, () => {
		it.for([
			DataSourceType.Prometheus,
			DataSourceType.VictoriaMetrics,
			DataSourceType.Loki,
			DataSourceType.VictoriaLogs,
		])("leaves %s without a read-only warning", async (type, { expect }) => {
			const wrapper = await mountAction({ creationType: type })

			expect(readOnlyWarning(wrapper).exists()).toBe(false)
		})

		it.for([
			DataSourceType.PostgreSQL,
			DataSourceType.Supabase,
			DataSourceType.MySQL,
			DataSourceType.MariaDB,
		])("warns that %s needs a read-only user", async (type, { expect }) => {
			const wrapper = await mountAction({ creationType: type })
			const key = `settings.action-modals.data-source-upsert.read-only-warning.${type}`

			expect(readOnlyWarning(wrapper).text()).toBe(
				t(key, { link: t(`${key}-link`) }),
			)
			expect(
				readOnlyWarning(wrapper).element.compareDocumentPosition(
					wrapper.get("form").element,
				),
			).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
		})
	})

	describe("advanced section", { concurrent: false }, () => {
		it("starts closed when connecting", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})

			expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe("false")
		})

		it("starts closed when editing without a value inside", async ({
			expect,
		}) => {
			const wrapper = await mountAction({ updateTarget: EXISTING_WITH_LOGIN })

			expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe("false")
		})

		it.for([
			{ name: "a stored certificate", input: EXISTING_WITH_CA },
			{ name: "a stored opensearch field", input: EXISTING_OPENSEARCH },
		])("starts open when editing $name", async ({ input }, { expect }) => {
			const wrapper = await mountAction({ updateTarget: input })

			expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe("true")
		})

		it("opens when the trigger is clicked", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await advancedTrigger(wrapper).trigger("click")

			expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe("true")
		})

		it("sends a field inside after the section is closed again", async ({
			expect,
		}) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await advancedTrigger(wrapper).trigger("click")
			await fields(wrapper).name.setValue("Prod metrics")
			await fields(wrapper).url.setValue("http://prometheus.test")
			await fields(wrapper).caCertificate.setValue(CA_CERTIFICATE)
			await advancedTrigger(wrapper).trigger("click")
			await submit(wrapper)

			expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe("false")
			expect(calls).toHaveLength(1)
			expect(calls[0]?.body).toEqual({
				type: DataSourceType.Prometheus,
				name: "Prod metrics",
				url: "http://prometheus.test",
				credentials: {
					kind: "basic",
					username: "",
					password: "",
					caCertificate: CA_CERTIFICATE,
				},
			})
		})

		it("opens when a field inside fails validation", async ({ expect }) => {
			const calls = mockEndpoint("POST", "/api/data-sources", () => ({
				id: EXISTING.id,
			}))
			const wrapper = await mountAction({
				creationType: DataSourceType.OpenSearch,
			})
			await openSearchFields(wrapper).name.setValue("Prod logs")
			await openSearchFields(wrapper).url.setValue("https://opensearch.test")
			await openSearchFields(wrapper).index.setValue("logs-*")
			await openSearchFields(wrapper).levelField.setValue("x".repeat(257))
			await submit(wrapper)

			expect(calls).toHaveLength(0)
			expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe("true")
		})

		it("stays closed when only a field outside fails validation", async ({
			expect,
		}) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fields(wrapper).url.setValue("http://prometheus.test")
			await submit(wrapper)

			expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe("false")
		})

		it.for([
			{
				name: "connecting",
				input: {
					props: { creationType: DataSourceType.Prometheus },
					method: "POST",
					path: "/api/data-sources",
					expected: {
						type: DataSourceType.Prometheus,
						name: "Prod metrics",
						url: "https://prometheus.test",
						credentials: {
							kind: "basic",
							username: "",
							password: "",
							caCertificate: CA_CERTIFICATE,
						},
					},
				},
			},
			{
				name: "editing",
				input: {
					props: { updateTarget: EXISTING },
					method: "PUT",
					path: `/api/data-sources/${EXISTING.id}`,
					expected: {
						url: "https://prometheus.test",
						credentials: { kind: "basic", caCertificate: CA_CERTIFICATE },
					},
				},
			},
		] as const)(
			"opens and shows a rejected certificate on its field when $name",
			async ({ input }, { expect }) => {
				const calls = mockEndpoint(
					input.method,
					input.path,
					statusError(DataSourceStatus.InvalidCACertificate),
				)
				const wrapper = await mountAction(input.props)
				await fillCertificateForm(wrapper)
				await submit(wrapper)

				expect(advancedTrigger(wrapper).attributes("aria-expanded")).toBe(
					"true",
				)
				expect(caCertificateError(wrapper)).toBe(
					t(
						`${UPSERT}.error-message.status.${DataSourceStatus.InvalidCACertificate}.description`,
					),
				)
				expect.soft(calls).toHaveLength(1)
				expect.soft(calls[0]?.body).toEqual(input.expected)
				expect.soft(toast.custom).not.toHaveBeenCalled()
				expect.soft(wrapper.emitted("close")).toBeUndefined()
			},
		)

		it("keeps a rejected certificate's error when another field changes", async ({
			expect,
		}) => {
			mockEndpoint(
				"POST",
				"/api/data-sources",
				statusError(DataSourceStatus.InvalidCACertificate),
			)
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			await fillCertificateForm(wrapper)
			await submit(wrapper)
			await fields(wrapper).name.setValue("Staging metrics")
			await settleValidation()

			expect(caCertificateError(wrapper)).toBe(
				t(
					`${UPSERT}.error-message.status.${DataSourceStatus.InvalidCACertificate}.description`,
				),
			)
		})

		it.for([
			{ name: "certificate", input: "caCertificate" },
			{ name: "url", input: "url" },
		] as const)(
			"clears a rejected certificate's error when the $name changes",
			async ({ input }, { expect }) => {
				mockEndpoint(
					"POST",
					"/api/data-sources",
					statusError(DataSourceStatus.InvalidCACertificate),
				)
				const wrapper = await mountAction({
					creationType: DataSourceType.Prometheus,
				})
				await fillCertificateForm(wrapper)
				await submit(wrapper)
				await fields(wrapper)[input].setValue("https://other.test")
				await settleValidation()

				expect(caCertificateError(wrapper)).toBeNull()
			},
		)

		it("reports a rejection by toast when the certificate changed meanwhile", async ({
			expect,
		}) => {
			const rejectCertificate = statusError(
				DataSourceStatus.InvalidCACertificate,
			)
			const wrapper = await mountAction({
				creationType: DataSourceType.Prometheus,
			})
			// the certificate is replaced while the request is pending
			const calls = mockEndpoint(
				"POST",
				"/api/data-sources",
				async (call, event) => {
					await fields(wrapper).caCertificate.setValue("replacement")

					return rejectCertificate(call, event)
				},
			)
			await fillCertificateForm(wrapper)
			await submit(wrapper)

			const rendered = vi
				.mocked(toast.custom)
				.mock.calls.map((call) => renderToastProps(call[0]))

			expect(caCertificateError(wrapper)).toBeNull()
			expect.soft(calls).toHaveLength(1)
			expect.soft(rendered).toHaveLength(1)
			expect
				.soft(rendered[0]?.description)
				.toBe(
					t(
						`${UPSERT}.error-message.status.${DataSourceStatus.InvalidCACertificate}.description`,
					),
				)
		})
	})

	describe("field help", { concurrent: false }, () => {
		beforeEach(clearTeleportedOverlays)

		it("explains where supabase keeps its connection string", async ({
			expect,
		}) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Supabase,
			})
			const help = helpButtons(wrapper)
			await openPopover(at(help, 0))

			expect(help).toHaveLength(2)
			expect(document.body.textContent).toContain(
				t(`${UPSERT}.url-field.supabase-help.placeholders.credentials`),
			)
			expect(document.body.textContent).toContain(
				t(`${UPSERT}.url-field.supabase-help.placeholders.user`),
			)
		})

		it("explains where supabase keeps its CA certificate", async ({
			expect,
		}) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.Supabase,
			})
			await openPopover(at(helpButtons(wrapper), 1))

			expect(document.body.textContent).toContain(
				t(`${UPSERT}.creds-ca-field.help`),
			)
			expect(document.body.textContent).toContain(
				t(`${UPSERT}.creds-ca-field.supabase-help.placeholders.file`),
			)
		})

		it("gives postgresql only the CA certificate help", async ({ expect }) => {
			const wrapper = await mountAction({
				creationType: DataSourceType.PostgreSQL,
			})
			const help = helpButtons(wrapper)
			await openPopover(at(help, 0))

			expect(help).toHaveLength(1)
			expect(document.body.textContent).toContain(
				t(`${UPSERT}.creds-ca-field.help`),
			)
			expect(document.body.textContent).not.toContain(
				t(`${UPSERT}.creds-ca-field.supabase-help.placeholders.file`),
			)
		})

		// the first help button is the index's
		it.for([
			{ type: DataSourceType.OpenSearch, field: "time", button: 1 },
			{ type: DataSourceType.OpenSearch, field: "message", button: 2 },
			{ type: DataSourceType.OpenSearch, field: "level", button: 3 },
			{ type: DataSourceType.Elasticsearch, field: "time", button: 1 },
			{ type: DataSourceType.Elasticsearch, field: "message", button: 2 },
			{ type: DataSourceType.Elasticsearch, field: "level", button: 3 },
		])(
			"explains the $field field of an $type data source",
			async ({ type, field, button }, { expect }) => {
				const wrapper = await mountAction({ creationType: type })
				await openPopover(at(helpButtons(wrapper), button))

				expect(document.body.textContent).toContain(
					t(`${UPSERT}.opensearch-${field}-field.help.${type}`),
				)
			},
		)

		it.for([
			{ field: "message", button: 2 },
			{ field: "level", button: 3 },
		])(
			"keeps the elasticsearch hint out of the $field help of opensearch",
			async ({ field, button }, { expect }) => {
				const wrapper = await mountAction({
					creationType: DataSourceType.OpenSearch,
				})
				await openPopover(at(helpButtons(wrapper), button))

				expect(document.body.textContent).not.toContain(
					t(`${UPSERT}.opensearch-${field}-field.help.elasticsearch`),
				)
			},
		)
	})
})

function readOnlyWarning(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	return wrapper.find(".border-status-warning\\/30")
}

// the message the certificate field points at, or null while it is valid
function caCertificateError(
	wrapper: Awaited<ReturnType<typeof mountAction>>,
): string | null {
	const textarea = fields(wrapper).caCertificate

	if (textarea.attributes("aria-invalid") !== "true") {
		return null
	}

	const ids = textarea.attributes("aria-describedby")?.split(" ") ?? []
	const message = ids
		.map((id) => wrapper.find(`#${id}[role='alert']`))
		.find((m) => m.exists())

	return message?.text() ?? null
}

async function fillCertificateForm(
	wrapper: Awaited<ReturnType<typeof mountAction>>,
) {
	await fields(wrapper).name.setValue("Prod metrics")
	await fields(wrapper).url.setValue("https://prometheus.test")
	await fields(wrapper).caCertificate.setValue(CA_CERTIFICATE)
}

// vee-validate debounces validation on a timer the frozen clock holds
async function settleValidation() {
	await vi.advanceTimersByTimeAsync(5)
}

function advancedTrigger(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	return findButtonByText(wrapper, t(`${UPSERT}.advanced-section`))
}

function helpButtons(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	return wrapper
		.findAll("button")
		.filter((b) => b.text() === t(`${UPSERT}.help-button`))
}

// reka opens a popover on the pointerdown and click a user's click sends
async function openPopover(trigger: DOMWrapper<HTMLButtonElement>) {
	await trigger.trigger("pointerdown", { button: 0 })
	await trigger.trigger("click")
	await nextTick()
}

function resetButtons(wrapper: Awaited<ReturnType<typeof mountAction>>) {
	return wrapper
		.findAll("button")
		.filter((b) => b.text() === t(`${UPSERT}.reset-button`))
}
