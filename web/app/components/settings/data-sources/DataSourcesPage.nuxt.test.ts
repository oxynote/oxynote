import { flushPromises, type VueWrapper } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { toast } from "vue-sonner"
import {
	clearQueryCache,
	disposeMockEndpoints,
	runInApp,
	seedQueryData,
} from "~/composables/api/test-helpers"
import DataSourceStatusIcon from "../../DataSourceStatusIcon.vue"
import SettingsCard from "../Card.vue"
import SettingsDateColumn from "../DateColumn.vue"
import DataSourcesPage from "./DataSourcesPage.vue"
import {
	at,
	clearTeleportedOverlays,
	findButtonByText,
	menuItem,
	mockResourceManagers,
	mountUnderTooltipProvider,
	openTooltipText,
	raisedToasts,
	seedAuthOrganization,
	seedAuthSession,
	settleMutations,
	stubViewportMatches,
	t,
} from "../../test-helpers"

type Feed = "metrics" | "logs"
type Filter = "all" | Feed

vi.mock("vue-sonner", () => ({
	toast: { custom: vi.fn(), dismiss: vi.fn() },
}))

// every type in the order the page lists them, with the block kind it feeds
const TYPES: { type: DataSourceType; feed: Feed }[] = [
	{ type: DataSourceType.Prometheus, feed: "metrics" },
	{ type: DataSourceType.VictoriaMetrics, feed: "metrics" },
	{ type: DataSourceType.Loki, feed: "logs" },
	{ type: DataSourceType.VictoriaLogs, feed: "logs" },
	{ type: DataSourceType.OpenSearch, feed: "logs" },
	{ type: DataSourceType.Elasticsearch, feed: "logs" },
	{ type: DataSourceType.PostgreSQL, feed: "metrics" },
	{ type: DataSourceType.Supabase, feed: "metrics" },
	{ type: DataSourceType.MySQL, feed: "metrics" },
	{ type: DataSourceType.MariaDB, feed: "metrics" },
]
const FEEDS: Feed[] = ["metrics", "logs"]

// the query cache and the vue-sonner module mock are app-wide, and the
// filter list, the options menus and the tooltips are teleported into the
// shared <body>
describe("<DataSourcesPage>", { concurrent: false }, () => {
	beforeEach(() => {
		clearQueryCache()
		clearTeleportedOverlays()
		vi.mocked(toast.custom).mockReset()
		seedAuthSession({ id: "u1" })
		seedAuthOrganization({ members: [{ userId: "u1", role: "owner" }] })
	})

	afterEach(disposeMockEndpoints)

	it("shows the page's title and description", async ({ expect }) => {
		seedDataSources([])
		const { wrapper } = await mountPage()

		expect(wrapper.get("h2").text()).toBe(t("settings.data-sources.title"))
		expect(wrapper.text()).toContain(t("settings.data-sources.description"))
	})

	it("asks to go back when the back button is clicked", async ({ expect }) => {
		stubViewportMatches(false)
		seedDataSources([])
		const { wrapper, page } = await mountPage()
		await findButtonByText(
			wrapper,
			t("settings.back-button-screen-reader-hint"),
		).trigger("click")

		expect(page.emitted("back")).toEqual([[]])
	})

	describe("filter", { concurrent: false }, () => {
		it("starts on all sources", async ({ expect }) => {
			seedDataSources([])
			const { wrapper } = await mountPage()

			expect(filterTrigger(wrapper).text()).toBe(
				t("settings.data-sources.filters.all"),
			)
		})

		it("offers all sources, then metrics and logs below a separator", async ({
			expect,
		}) => {
			seedDataSources([])
			const { wrapper } = await mountPage()
			await openFilter(wrapper)

			expect(
				Array.from(
					document.body.querySelectorAll(
						"[role='option'], [data-slot='select-separator']",
					),
				).map((el) =>
					el.getAttribute("role") === "option" ? el.textContent.trim() : null,
				),
			).toEqual([
				t("settings.data-sources.filters.all"),
				null,
				t("settings.data-sources.filters.metrics"),
				t("settings.data-sources.filters.logs"),
			])
		})

		it.for(FEEDS)(
			"shows the %s filter once it is picked",
			async (feed, { expect }) => {
				seedDataSources([])
				const { wrapper } = await mountPage()

				await pickFilter(wrapper, feed)

				expect(filterTrigger(wrapper).text()).toBe(
					t(`settings.data-sources.filters.${feed}`),
				)
			},
		)

		it.for(FEEDS)(
			"keeps only the connected data sources that feed %s",
			async (feed, { expect }) => {
				seedDataSources(oneOfEachType())
				const { wrapper } = await mountPage()

				await pickFilter(wrapper, feed)

				const expected = typesFeeding(feed)
				expect
					.soft(connectedNames(wrapper))
					.toEqual(expected.map((type) => `${type} source`))
				expect.soft(listLabel(wrapper, 0)).toEqual({
					title: t("settings.data-sources.connected-title"),
					count: String(expected.length),
				})
			},
		)

		it.for(FEEDS)(
			"keeps only the available types that feed %s",
			async (feed, { expect }) => {
				seedDataSources([])
				const { wrapper } = await mountPage()

				await pickFilter(wrapper, feed)

				const expected = typesFeeding(feed)
				expect
					.soft(availableLabels(wrapper))
					.toEqual(expected.map(creationLabel))
				expect.soft(listLabel(wrapper, 1)).toEqual({
					title: t("settings.data-sources.available-title"),
					count: String(expected.length),
				})
			},
		)

		it("filters on a narrow screen too", async ({ expect }) => {
			stubViewportMatches(false)
			seedDataSources(oneOfEachType())
			const { wrapper } = await mountPage()
			await pickFilter(wrapper, "logs")

			expect
				.soft(connectedNames(wrapper))
				.toEqual(typesFeeding("logs").map((type) => `${type} source`))
			expect
				.soft(availableLabels(wrapper))
				.toEqual(typesFeeding("logs").map(creationLabel))
		})

		it("says nothing matches when no connected data source passes the filter", async ({
			expect,
		}) => {
			seedDataSources([makeDataSource()])
			const { wrapper } = await mountPage()
			await pickFilter(wrapper, "logs")

			expect.soft(connectedRows(wrapper)).toHaveLength(0)
			expect
				.soft(wrapper.findComponent(SettingsCard).text())
				.toBe(t("settings.data-sources.none-matching-filter"))
			expect.soft(listLabel(wrapper, 0)).toEqual({
				title: t("settings.data-sources.connected-title"),
				count: String(0),
			})
		})

		it("brings both lists back in full when all sources is picked again", async ({
			expect,
		}) => {
			seedDataSources(oneOfEachType())
			const { wrapper } = await mountPage()
			await pickFilter(wrapper, "logs")
			await pickFilter(wrapper, "all")

			expect.soft(connectedRows(wrapper)).toHaveLength(TYPES.length)
			expect
				.soft(availableLabels(wrapper))
				.toEqual(TYPES.map(({ type }) => creationLabel(type)))
			expect
				.soft(filterTrigger(wrapper).text())
				.toBe(t("settings.data-sources.filters.all"))
		})
	})

	describe("connected data sources", { concurrent: false }, () => {
		it("counts the connected data sources in the pill beside the list's label", async ({
			expect,
		}) => {
			seedDataSources([
				makeDataSource({ id: "ds1", name: "First" }),
				makeDataSource({ id: "ds2", name: "Second" }),
			])
			const { wrapper } = await mountPage()

			expect(listLabel(wrapper, 0)).toEqual({
				title: t("settings.data-sources.connected-title"),
				count: String(2),
			})
		})

		it("lists the data sources in the order the API returns them", async ({
			expect,
		}) => {
			seedDataSources([
				makeDataSource({ id: "ds1", name: "Logs", type: DataSourceType.Loki }),
				makeDataSource({ id: "ds2", name: "Metrics" }),
				makeDataSource({
					id: "ds3",
					name: "Orders",
					type: DataSourceType.MySQL,
				}),
			])
			const { wrapper } = await mountPage()

			expect(connectedNames(wrapper)).toEqual(["Logs", "Metrics", "Orders"])
		})

		it("leaves out a data source that is still being inserted", async ({
			expect,
		}) => {
			seedDataSources([
				makeDataSource({ id: "ds1", name: "Saved" }),
				makeDataSource({
					id: "ds2",
					name: "Pending",
					status: DataSourceStatus.LocalOptimisticInsert,
				}),
			])
			const { wrapper } = await mountPage()

			expect.soft(connectedNames(wrapper)).toEqual(["Saved"])
			expect.soft(listLabel(wrapper, 0)).toEqual({
				title: t("settings.data-sources.connected-title"),
				count: String(1),
			})
		})

		it("leaves out a data source of a type this build does not know", async ({
			expect,
		}) => {
			seedDataSources([
				makeDataSource({ id: "ds1", name: "Known" }),
				makeDataSource({
					id: "ds2",
					name: "Unknown",
					type: "from-a-newer-server" as unknown as DataSourceType,
				}),
			])
			const { wrapper } = await mountPage()

			expect.soft(connectedNames(wrapper)).toEqual(["Known"])
			expect.soft(listLabel(wrapper, 0)).toEqual({
				title: t("settings.data-sources.connected-title"),
				count: String(1),
			})
		})

		it("says nothing is connected yet when the list is empty", async ({
			expect,
		}) => {
			seedDataSources([])
			const { wrapper } = await mountPage()

			expect
				.soft(wrapper.findComponent(SettingsCard).text())
				.toBe(t("settings.data-sources.none-connected"))
			expect.soft(listLabel(wrapper, 0)).toEqual({
				title: t("settings.data-sources.connected-title"),
				count: String(0),
			})
		})

		it.for(TYPES)(
			"shows a $type data source's name, feed, type and URL",
			async ({ type, feed }, { expect }) => {
				const dataSource = makeDataSource({ type: type })
				seedDataSources([dataSource])

				const { wrapper } = await mountPage()

				const row = at(connectedRows(wrapper), 0)
				expect.soft(row.get("span.truncate").text()).toBe(dataSource.name)
				expect
					.soft(feedPills(row))
					.toEqual([t(`settings.data-sources.filters.${feed}`)])
				expect.soft(row.text()).toContain(
					t("settings.data-sources.type-and-url", {
						type: t(`settings.data-sources.${type}.title`),
						url: dataSource.url,
					}),
				)
				expect
					.soft(row.findComponent(DataSourceStatusIcon).props("dataSource"))
					.toEqual(dataSource)
			},
		)

		it.for([
			{ type: DataSourceType.Prometheus, status: DataSourceStatus.Success },
			{ type: DataSourceType.Loki, status: DataSourceStatus.Unreachable },
			{
				type: DataSourceType.PostgreSQL,
				status: DataSourceStatus.NotReadOnly,
			},
		])(
			"explains the $status status of a $type data source in a tooltip",
			async ({ type, status }, { expect, onTestFinished }) => {
				seedDataSources([makeDataSource({ type: type, status: status })])
				const { wrapper } = await mountPage()
				// reka closes an open tooltip when another one opens. By then the
				// next test has cleared the teleported body, so a tooltip left
				// mounted here would be patched after its node is gone.
				onTestFinished(() => {
					wrapper.unmount()
				})

				await wrapper.get("[data-slot='tooltip-trigger']").trigger("focus")
				await flushPromises()

				expect(openTooltipText(wrapper)).toBe(
					t(`settings.data-sources.${type}.status-messages.${status}`),
				)
			},
		)

		it.for(TYPES)(
			"shows when a $type data source was connected on a wide screen",
			async ({ type }, { expect }) => {
				stubViewportMatches(true)
				const dataSource = makeDataSource({ type: type })
				seedDataSources([dataSource])

				const { wrapper } = await mountPage()

				expect(
					at(connectedRows(wrapper), 0)
						.findComponent(SettingsDateColumn)
						.findAll("span")
						.map((line) => line.text()),
				).toEqual([
					t(`settings.data-sources.${type}.connected-label`),
					shortDate(dataSource.createdAt),
				])
			},
		)

		it("leaves the connection date out on a narrow screen", async ({
			expect,
		}) => {
			stubViewportMatches(false)
			seedDataSources([makeDataSource()])
			const { wrapper } = await mountPage()

			expect.soft(connectedRows(wrapper)).toHaveLength(1)
			expect
				.soft(wrapper.findComponent(SettingsDateColumn).exists())
				.toBe(false)
		})

		it.for(TYPES)(
			"labels a $type data source's options menu for screen readers",
			async ({ type }, { expect }) => {
				seedDataSources([makeDataSource({ type: type })])

				const { wrapper } = await mountPage()

				expect(wrapper.get("[data-slot='dropdown-menu-trigger']").text()).toBe(
					t(`settings.data-sources.${type}.option-button-screen-reader-hint`),
				)
			},
		)

		it("offers the URL copy, the update and a destructive removal in the options menu", async ({
			expect,
		}) => {
			seedDataSources([makeDataSource()])
			const { wrapper } = await mountPage()
			await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

			expect(openMenuItems()).toEqual([
				t("settings.data-sources.copy-url"),
				t("settings.data-sources.prometheus.options.update.title"),
				t("settings.data-sources.prometheus.options.delete.title"),
			])
			expect(
				menuItem(
					t("settings.data-sources.prometheus.options.delete.title"),
				).getAttribute("data-variant"),
			).toBe("destructive")
		})

		it("copies a data source's URL from its options menu", async ({
			expect,
		}) => {
			const writeText = vi
				.spyOn(navigator.clipboard, "writeText")
				.mockResolvedValue(undefined)
			seedDataSources([makeDataSource()])
			const { wrapper, page } = await mountPage()
			await wrapper.get("[data-slot='dropdown-menu-trigger']").trigger("click")

			menuItem(t("settings.data-sources.copy-url")).click()
			await flushPromises()

			expect
				.soft(writeText)
				.toHaveBeenCalledExactlyOnceWith("http://prometheus.test")
			expect
				.soft(raisedToasts())
				.toMatchObject([
					{ type: "success", title: t("settings.data-sources.url-copied") },
				])
			expect.soft(page.emitted("data-source-update")).toBeUndefined()
			expect.soft(page.emitted("data-source-removal")).toBeUndefined()
		})

		it.for(TYPES)(
			"asks to update a $type data source picked from its options menu",
			async ({ type }, { expect }) => {
				const dataSource = makeDataSource({ type: type })
				seedDataSources([dataSource])
				const { wrapper, page } = await mountPage()
				await wrapper
					.get("[data-slot='dropdown-menu-trigger']")
					.trigger("click")

				menuItem(
					t(`settings.data-sources.${type}.options.update.title`),
				).click()
				await nextTick()

				expect.soft(page.emitted("data-source-update")).toEqual([[dataSource]])
				expect.soft(page.emitted("data-source-removal")).toBeUndefined()
			},
		)

		it.for(TYPES)(
			"asks to remove a $type data source picked from its options menu",
			async ({ type }, { expect }) => {
				const dataSource = makeDataSource({ type: type })
				seedDataSources([dataSource])
				const { wrapper, page } = await mountPage()
				await wrapper
					.get("[data-slot='dropdown-menu-trigger']")
					.trigger("click")

				menuItem(
					t(`settings.data-sources.${type}.options.delete.title`),
				).click()
				await nextTick()

				expect.soft(page.emitted("data-source-removal")).toEqual([[dataSource]])
				expect.soft(page.emitted("data-source-update")).toBeUndefined()
			},
		)

		it("acts on the data source whose options menu was opened", async ({
			expect,
		}) => {
			const second = makeDataSource({
				id: "ds2",
				name: "Logs",
				type: DataSourceType.Loki,
				url: "http://loki.test",
			})
			seedDataSources([makeDataSource(), second])
			const { wrapper, page } = await mountPage()
			await at(connectedRows(wrapper), 1)
				.get("[data-slot='dropdown-menu-trigger']")
				.trigger("click")

			menuItem(t("settings.data-sources.loki.options.update.title")).click()
			await nextTick()

			expect(page.emitted("data-source-update")).toEqual([[second]])
		})
	})

	describe("available types", { concurrent: false }, () => {
		it("lists every type and counts them in the pill beside the list's label", async ({
			expect,
		}) => {
			seedDataSources([])
			const { wrapper } = await mountPage()

			expect
				.soft(availableLabels(wrapper))
				.toEqual(TYPES.map(({ type }) => creationLabel(type)))
			expect.soft(listLabel(wrapper, 1)).toEqual({
				title: t("settings.data-sources.available-title"),
				count: String(TYPES.length),
			})
		})

		it.for(TYPES)(
			"shows the $type type's title, feed and description",
			async ({ type, feed }, { expect }) => {
				seedDataSources([])

				const { wrapper } = await mountPage()

				const button = creationButton(wrapper, type)
				expect
					.soft(button.get("span.truncate").text())
					.toBe(t(`settings.data-sources.${type}.title`))
				expect
					.soft(feedPills(button))
					.toEqual([t(`settings.data-sources.filters.${feed}`)])
				expect
					.soft(button.text())
					.toContain(t(`settings.data-sources.${type}.description`))
			},
		)

		it.for(TYPES)(
			"asks to connect a new $type data source",
			async ({ type }, { expect }) => {
				seedDataSources([])
				const { wrapper, page } = await mountPage()

				await creationButton(wrapper, type).trigger("click")

				expect(page.emitted("data-source-creation")).toEqual([[type]])
			},
		)

		it("keeps a type listed when one of it is already connected", async ({
			expect,
		}) => {
			seedDataSources([makeDataSource()])
			const { wrapper } = await mountPage()

			expect.soft(connectedRows(wrapper)).toHaveLength(1)
			expect
				.soft(availableLabels(wrapper))
				.toEqual(TYPES.map(({ type }) => creationLabel(type)))
		})
	})

	describe(
		"for a member who does not manage data sources",
		{ concurrent: false },
		() => {
			beforeEach(() => {
				seedAuthOrganization({ members: [{ userId: "u1", role: "member" }] })
			})

			it("lists the connections without the types to connect", async ({
				expect,
			}) => {
				seedDataSources([makeDataSource()])
				const accessCalls = mockResourceManagers()

				const { wrapper } = await mountPage()
				await settleMutations()

				expect.soft(connectedNames(wrapper)).toEqual(["Prod metrics"])
				expect.soft(wrapper.findAll("h3")).toHaveLength(1)
				expect.soft(listLabel(wrapper, 0)).toEqual({
					title: t("settings.data-sources.connected-title"),
					count: "1",
				})
				expect.soft(availableLabels(wrapper)).toEqual([])
				expect.soft(accessCalls).toHaveLength(1)
			})

			it("tells the member to ask an owner when nothing is connected", async ({
				expect,
			}) => {
				seedDataSources([])
				const accessCalls = mockResourceManagers()

				const { wrapper } = await mountPage()
				await settleMutations()

				expect
					.soft(wrapper.findComponent(SettingsCard).text())
					.toBe(t("settings.data-sources.none-connected-non-owner"))
				expect.soft(accessCalls).toHaveLength(1)
			})

			it("offers only the URL copy in a data source's options menu", async ({
				expect,
			}) => {
				seedDataSources([makeDataSource()])
				const accessCalls = mockResourceManagers()
				const { wrapper } = await mountPage()
				await settleMutations()
				await wrapper
					.get("[data-slot='dropdown-menu-trigger']")
					.trigger("click")

				expect
					.soft(openMenuItems())
					.toEqual([t("settings.data-sources.copy-url")])
				expect.soft(accessCalls).toHaveLength(1)
			})

			it("keeps the filter for the connected list", async ({ expect }) => {
				seedDataSources(oneOfEachType())
				mockResourceManagers()
				const { wrapper } = await mountPage()
				await pickFilter(wrapper, "logs")

				expect(connectedNames(wrapper)).toEqual(
					typesFeeding("logs").map((type) => `${type} source`),
				)
			})
		},
	)

	describe(
		"for a member who manages data sources",
		{ concurrent: false },
		() => {
			beforeEach(() => {
				seedAuthOrganization({ members: [{ userId: "u1", role: "member" }] })
			})

			it("lists the types to connect", async ({ expect }) => {
				seedDataSources([])
				const accessCalls = mockResourceManagers(["data-sources"])

				const { wrapper } = await mountPage()
				await settleMutations()

				expect
					.soft(availableLabels(wrapper))
					.toEqual(TYPES.map(({ type }) => creationLabel(type)))
				expect.soft(accessCalls).toHaveLength(1)
			})

			it("offers the update and the removal in a data source's options menu", async ({
				expect,
			}) => {
				seedDataSources([makeDataSource()])
				const accessCalls = mockResourceManagers(["data-sources"])
				const { wrapper } = await mountPage()
				await settleMutations()
				await wrapper
					.get("[data-slot='dropdown-menu-trigger']")
					.trigger("click")

				expect
					.soft(openMenuItems())
					.toEqual([
						t("settings.data-sources.copy-url"),
						t("settings.data-sources.prometheus.options.update.title"),
						t("settings.data-sources.prometheus.options.delete.title"),
					])
				expect.soft(accessCalls).toHaveLength(1)
			})
		},
	)
})

function makeDataSource(overrides: Partial<DataSource> = {}): DataSource {
	return {
		id: "ds1".padEnd(20, "0"),
		name: "Prod metrics",
		type: DataSourceType.Prometheus,
		url: "http://prometheus.test",
		settings: {},
		status: DataSourceStatus.Success,
		createdAt: "2026-01-01T00:00:00Z",
		updatedAt: null,
		...overrides,
	}
}

function oneOfEachType(): DataSource[] {
	return TYPES.map(({ type }) =>
		makeDataSource({ id: `ds-${type}`, name: `${type} source`, type: type }),
	)
}

function typesFeeding(feed: Feed): DataSourceType[] {
	return TYPES.filter((entry) => entry.feed === feed).map(({ type }) => type)
}

function seedDataSources(dataSources: DataSource[]) {
	seedQueryData(["data-sources", "list"], dataSources)
}

async function mountPage() {
	const wrapper = await mountUnderTooltipProvider(DataSourcesPage, {})

	return { wrapper, page: wrapper.findComponent(DataSourcesPage) }
}

function creationLabel(type: DataSourceType) {
	return t(`settings.action-modals.data-source-upsert.title.creation.${type}`)
}

function creationButton(wrapper: VueWrapper, type: DataSourceType) {
	return wrapper.get(`button[aria-label="${creationLabel(type)}"]`)
}

// the labels of the buttons that connect a new data source, in page order.
// The filter is the only other labelled button on the page.
function availableLabels(wrapper: VueWrapper) {
	return wrapper
		.findAll("button[aria-label]")
		.map((button) => button.attributes("aria-label"))
		.filter((label) => label !== t("settings.data-sources.filter-label"))
}

// a row is a direct child of the card and holds its own options menu
function connectedRows(wrapper: VueWrapper) {
	const card = wrapper.findComponent(SettingsCard)

	return card
		.findAll("div")
		.filter(
			(div) =>
				div.element.parentElement === card.element &&
				div.find("[data-slot='dropdown-menu-trigger']").exists(),
		)
}

// the name is the only line of a row that is a truncating span
function connectedNames(wrapper: VueWrapper) {
	return connectedRows(wrapper).map((row) => row.get("span.truncate").text())
}

// a pill is a round span. A type's logo is one too, so icons are skipped.
function feedPills(container: ReturnType<VueWrapper["get"]>) {
	return container
		.findAll("span.rounded-full:not(.iconify)")
		.map((pill) => pill.text())
}

function filterTrigger(wrapper: VueWrapper) {
	return wrapper.get(
		`button[aria-label="${t("settings.data-sources.filter-label")}"]`,
	)
}

async function openFilter(wrapper: VueWrapper) {
	await filterTrigger(wrapper).trigger("keydown", { key: "Enter" })
	await nextTick()
}

// the open list is teleported into <body>. An option waits two ticks
// before it takes a key press, so the pick needs a full flush to land.
async function pickFilter(wrapper: VueWrapper, filter: Filter) {
	await openFilter(wrapper)

	const label = t(`settings.data-sources.filters.${filter}`)
	const option = Array.from(
		document.body.querySelectorAll("[role='option']"),
	).find((o) => o.textContent.trim() === label)
	if (!option) {
		throw new Error(`no filter option "${label}"`)
	}

	option.dispatchEvent(
		new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
	)
	await flushPromises()
}

function openMenuItems() {
	return Array.from(
		document.body.querySelectorAll("[role='menu'] [role^='menuitem']"),
	).map((item) => item.textContent.trim())
}

function shortDate(date: string | Date) {
	return runInApp(() => useNuxtApp().$i18n.d(new Date(date), "short"))
}

// a list's label, and the count in the pill beside it
function listLabel(wrapper: VueWrapper, index: number) {
	const label = at(wrapper.findAll("h3"), index)

	return {
		// the title is the label's own text, outside the pill
		title: Array.from(label.element.childNodes)
			.filter((node) => node.nodeType === Node.TEXT_NODE)
			.map((node) => node.textContent)
			.join("")
			.trim(),
		count: label.find("span").text(),
	}
}
