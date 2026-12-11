import { mountSuspended } from "@nuxt/test-utils/runtime"
import {
	enableAutoUnmount,
	flushPromises,
	type Stubs,
	type VueWrapper,
} from "@vue/test-utils"
import { setResponseStatus } from "h3"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import { defineComponent, h, type PropType } from "vue"
import VisualizationContainer from "./VisualizationContainer.vue"
import { stubChartColorContext, variableTree } from "./test-helpers"
import {
	CONFIG_DEBOUNCE_MS,
	defaultMetricConfig,
	MetricSimulationPreset,
	type MetricConfig,
	VisualizationMiscUnit,
} from "./utils"
import {
	calculateYAxisBounds,
	type MultipleLineChartData,
} from "./visualizations"
import { useStickyPercentageAxisBounds } from "./visualizations/percentage-axis-bounds"
import { RefreshInterval, TimeRangePreset } from "~/utils/time-range"
import {
	clearQueryCache,
	disposeMockEndpoints,
	makeXid,
	mockDeferredEndpoint,
	mockEndpoint,
	runInApp,
	seedQueryData,
} from "~/composables/api/test-helpers"
import { VARIABLE_QUERY_KEYS } from "~/composables/api/useVariableAPI"
import {
	METRIC_REFRESH_INTERVAL_REFERENCE,
	METRIC_TIME_RANGE_REFERENCE,
} from "~/utils/variable"
import {
	at,
	findButtonByText,
	t,
	WAIT_FOR_OPTIONS,
} from "~/components/test-helpers"

const DATA_SOURCE_ID = makeXid("ds")
const QUERY_URL = `/api/data-sources/${DATA_SOURCE_ID}/query`
const DOCUMENT_ID = makeXid("doc")
const BRANCH_ID = makeXid("branch")
const PALETTE_RED = "oklch(57.7% 0.245 27.325)"
const PALETTE_GREEN = "oklch(62.7% 0.194 149.214)"

function simulationCheckURL(uid: string): string {
	return `/api/documents/${DOCUMENT_ID}/branches/${BRANCH_ID}/blocks/${uid}/run`
}

// the chart components draw through echarts onto a canvas happy-dom does
// not implement; the container's contract with them is which one it picks
// and what it hands over
const chartStubs = {
	LineChart: true,
	BarChart: true,
	GaugeChart: true,
}

const percentageAxisBoundsProbe = defineComponent({
	name: "LineChart",
	props: {
		seriesData: {
			type: Array as PropType<MultipleLineChartData>,
			required: true,
		},
		unit: { type: Object as PropType<MetricConfig["unit"]>, required: true },
		thresholds: {
			type: Array as PropType<NonNullable<MetricConfig["thresholds"]>>,
			default: () => [],
		},
		axisBounds: {
			type: Object as PropType<MetricConfig["axisBounds"]>,
			default: undefined,
		},
	},
	setup(props) {
		const thresholds = () =>
			props.thresholds.flatMap(({ value }) =>
				typeof value === "number" ? [{ value }] : [],
			)
		const bounds = useStickyPercentageAxisBounds(
			() => props.unit.type,
			() => props.axisBounds,
			() => [props.seriesData, thresholds()],
			(previous) =>
				calculateYAxisBounds(
					props.seriesData,
					thresholds(),
					0.1,
					props.axisBounds,
					props.unit.type,
					previous,
				),
		)

		return () =>
			h(
				"output",
				{ "data-test": "axis-maximum" },
				`${String(props.seriesData.at(-1)?.data.at(-1)?.[1])}:${String(bounds.value?.max)}`,
			)
	},
})

const chartProbeStubs = {
	...chartStubs,
	LineChart: percentageAxisBoundsProbe,
}

function seriesResult(value = 1): unknown {
	return {
		status: GenericQueryResultStatus.Ok,
		data: [
			{
				labels: { instance: "web-1" },
				metrics: [
					[1700000000, value],
					[1700000060, value + 1],
				],
			},
		],
	}
}

function metricConfig(overrides: Partial<MetricConfig> = {}): MetricConfig {
	return {
		...defaultMetricConfig(),
		dataSourceId: DATA_SOURCE_ID,
		visualizationType: GenericQueryChartType.Line,
		timeRange: TimeRangePreset.Last5Minutes,
		queries: [{ name: "Query 1", query: "up", legendFormat: "" }],
		...overrides,
	}
}

let uidCounter = 0

// the store tracks each block's next refresh by uid and keeps it for the
// whole document, so a shared uid would make later blocks look up to date
function nextUid(): string {
	uidCounter++

	return `metric-${uidCounter}`
}

function mountContainer(
	config: MetricConfig,
	props: Record<string, unknown> = {},
	stubs: Stubs = chartStubs,
) {
	return mountSuspended(VisualizationContainer, {
		props: { config: config, uid: nextUid(), ...props },
		global: { stubs },
	})
}

function chartNames(wrapper: VueWrapper): string[] {
	return ["LineChart", "BarChart", "GaugeChart"].filter((name) =>
		wrapper.findComponent({ name: name }).exists(),
	)
}

// the editor store, the query cache and the editable flag are shared
// app-wide, so these tests cannot interleave
describe("<VisualizationContainer>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		stubChartColorContext()
		// happy-dom loads no stylesheet, so the palette has no values
		document.documentElement.style.setProperty(
			"--selectable-color-1",
			PALETTE_RED,
		)
		document.documentElement.style.setProperty(
			"--selectable-color-6",
			PALETTE_GREEN,
		)
		clearQueryCache()
		useEditorMeta().setEditable(true)
		useEditorStore().setReviewableDiffActive(false)
		useEditorStore().updateActiveDocumentId(DOCUMENT_ID)
		useEditorStore().updateActiveBranchId(BRANCH_ID)
		useEditorStore().activateMetricBlockConfig(null)
	})

	afterEach(() => {
		vi.useRealTimers()
		document.documentElement.style.removeProperty("--selectable-color-1")
		document.documentElement.style.removeProperty("--selectable-color-6")
		disposeMockEndpoints()
	})

	it("asks for a data source before anything else", async ({ expect }) => {
		const wrapper = await mountContainer(
			metricConfig({ dataSourceId: null, queries: [] }),
		)

		expect(wrapper.text()).toContain(
			t("editor.metrics.status.data-source-not-selected.title"),
		)
		expect(wrapper.text()).toContain(
			t("editor.metrics.status.data-source-not-selected.normal-action-button"),
		)
	})

	it("offers only to view the metrics in read mode", async ({ expect }) => {
		useEditorMeta().setEditable(false)
		const wrapper = await mountContainer(
			metricConfig({ dataSourceId: null, queries: [] }),
		)

		expect(wrapper.text()).toContain(
			t(
				"editor.metrics.status.data-source-not-selected.readonly-action-button",
			),
		)
	})

	it("hides the action button when the host asks it to", async ({ expect }) => {
		const wrapper = await mountContainer(
			metricConfig({ dataSourceId: null, queries: [] }),
			{ hideEmptyActionButton: true },
		)

		expect(wrapper.findAll("button")).toHaveLength(0)
	})

	it("shows a bare placeholder for a missing data source in a simplified host", async ({
		expect,
	}) => {
		const wrapper = await mountContainer(
			metricConfig({ dataSourceId: null, queries: [] }),
			{ simplifiedEmpty: true },
		)

		expect(wrapper.text()).toBe(
			t("editor.metrics.status.simplified-config-in-progress.title"),
		)
	})

	it("reports that the queries returned nothing", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, () => ({
			status: GenericQueryResultStatus.NoData,
			data: [],
		}))
		const wrapper = await mountContainer(metricConfig())

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.no-data-loaded.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain(
			"The current configuration returned no data",
		)
	})

	it("keeps the title when the queries returned nothing", async ({
		expect,
	}) => {
		const calls = mockEndpoint("GET", QUERY_URL, () => ({
			status: GenericQueryResultStatus.NoData,
			data: [],
		}))
		const wrapper = await mountContainer(metricConfig({ title: "p99 latency" }))

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.no-data-loaded.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain("p99 latency")
		expect(calls.map((call) => call.query.q)).toEqual(["up", "up"])
	})

	it("sends no query while it is blank", async ({ expect }) => {
		const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())

		await mountContainer(
			metricConfig({
				queries: [{ name: "Query 1", query: " ", legendFormat: "" }],
			}),
		)
		await flushPromises()

		expect(calls).toHaveLength(0)
	})

	it("shows nothing while the first answer may still come quickly", async ({
		expect,
	}) => {
		const query = mockDeferredEndpoint("GET", QUERY_URL)

		const wrapper = await mountContainer(metricConfig())
		await query.reached
		await flushPromises()

		expect(wrapper.text()).not.toContain(
			t("editor.metrics.status.loading.title"),
		)
		expect(wrapper.text()).not.toContain(
			t("editor.metrics.status.no-data-loaded.title"),
		)
		expect(chartNames(wrapper)).toEqual([])
	})

	it("shows that the data is loading once the first answer is slow", async ({
		expect,
	}) => {
		const query = mockDeferredEndpoint("GET", QUERY_URL)

		const wrapper = await mountContainer(metricConfig())
		await query.reached

		// the delay starts with the mount, before fake timers could be set up
		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(t("editor.metrics.status.loading.title"))
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).not.toContain(
			t("editor.metrics.status.no-data-loaded.title"),
		)
		expect(chartNames(wrapper)).toEqual([])
		expect(wrapper.find(".i-svg-spinners\\:blocks-shuffle-3").exists()).toBe(
			true,
		)
	})

	it("keeps the title while the data is loading", async ({ expect }) => {
		const query = mockDeferredEndpoint("GET", QUERY_URL)

		const wrapper = await mountContainer(metricConfig({ title: "p99 latency" }))
		await query.reached

		// the delay starts with the mount, before fake timers could be set up
		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(t("editor.metrics.status.loading.title"))
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain("p99 latency")
		expect(query.calls.map((call) => call.query.q)).toEqual(["up", "up"])
	})

	it("replaces the loading state with the chart once the answer arrives", async ({
		expect,
	}) => {
		const query = mockDeferredEndpoint("GET", QUERY_URL)
		const wrapper = await mountContainer(metricConfig())
		await query.reached
		// the delay starts with the mount, before fake timers could be set up
		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(t("editor.metrics.status.loading.title"))
		}, WAIT_FOR_OPTIONS)
		query.resolve(seriesResult())

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["LineChart"])
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).not.toContain(
			t("editor.metrics.status.loading.title"),
		)
	})

	it("shows that the data is loading for a new time range after no data", async ({
		expect,
	}) => {
		let rangeChanged = false
		const calls = mockEndpoint("GET", QUERY_URL, () => {
			if (rangeChanged) {
				return new Promise(() => undefined)
			}

			return { status: GenericQueryResultStatus.NoData, data: [] }
		})
		const config = metricConfig()
		const wrapper = await mountContainer(config)
		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.no-data-loaded.title"),
			)
		}, WAIT_FOR_OPTIONS)

		const asked = calls.length
		rangeChanged = true
		await wrapper.setProps({
			config: { ...config, timeRange: TimeRangePreset.Last1Hour },
		})

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(t("editor.metrics.status.loading.title"))
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).not.toContain(
			t("editor.metrics.status.no-data-loaded.title"),
		)
		expect(calls.length).toBeGreaterThan(asked)
	})

	it("keeps the drawn chart while a new time range loads", async ({
		expect,
	}) => {
		let rangeChanged = false
		const calls = mockEndpoint("GET", QUERY_URL, () => {
			if (rangeChanged) {
				return new Promise(() => undefined)
			}

			return seriesResult()
		})
		const config = metricConfig()
		const wrapper = await mountContainer(config)
		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["LineChart"])
		}, WAIT_FOR_OPTIONS)

		const asked = calls.length
		rangeChanged = true
		vi.useFakeTimers()
		await wrapper.setProps({
			config: { ...config, timeRange: TimeRangePreset.Last1Hour },
		})
		// past the config debounce and the loading state's own delay
		await vi.advanceTimersByTimeAsync(1_000)

		expect(calls.length).toBeGreaterThan(asked)
		expect(chartNames(wrapper)).toEqual(["LineChart"])
		expect(wrapper.text()).not.toContain(
			t("editor.metrics.status.loading.title"),
		)
	})

	it("does not remember an old-query refresh completed during config debounce", async ({
		expect,
	}) => {
		const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult(80))
		const config = metricConfig({
			unit: {
				type: VisualizationMiscUnit.Percent0to100,
				custom: null,
			},
		})
		const wrapper = await mountContainer(config, {}, chartProbeStubs)
		const axisState = () => wrapper.get('[data-test="axis-maximum"]').text()

		await vi.waitFor(() => {
			expect(axisState()).toBe("81:100")
		}, WAIT_FOR_OPTIONS)
		await flushPromises()

		vi.useFakeTimers()
		await wrapper.setProps({ uid: "metric-config-debounce" })
		await vi.advanceTimersByTimeAsync(3_000)

		await wrapper.setProps({
			config: {
				...config,
				queries: [{ name: "Query 1", query: "rate", legendFormat: "" }],
			},
		})
		await vi.advanceTimersByTimeAsync(CONFIG_DEBOUNCE_MS / 2)
		const oldQueryEntry = runInApp(() =>
			useQueryCache()
				.getEntries()
				.find(
					({ key }) =>
						key[0] === "generic-query" &&
						key[1] === DATA_SOURCE_ID &&
						key[2] === "queries" &&
						key[3] === "up",
				),
		)
		if (!oldQueryEntry) {
			throw new Error("Expected query A to remain active during the debounce")
		}
		// Apply query A's delayed result while the container still renders its
		// debounced configuration.
		seedQueryData(oldQueryEntry.key, [seriesResult(138)])
		await flushPromises()
		expect(axisState()).toBe("139:140")

		await vi.advanceTimersByTimeAsync(CONFIG_DEBOUNCE_MS / 2)
		await flushPromises()
		expect(calls.some((call) => call.query.q === "rate")).toBe(true)
		expect(axisState()).toBe("81:100")
	})

	it("keeps expanded percentage bounds when only the legend format changes", async ({
		expect,
	}) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult(138))
		const config = metricConfig({
			unit: {
				type: VisualizationMiscUnit.Percent0to100,
				custom: null,
			},
		})
		const wrapper = await mountContainer(config, {}, chartProbeStubs)
		const axisState = () => wrapper.get('[data-test="axis-maximum"]').text()

		// pinia-colada can notify its active observer after the endpoint returns.
		// Wait for the chart before changing data in its active cache entry.
		await vi.waitFor(() => {
			expect(axisState()).toBe("139:140")
		}, WAIT_FOR_OPTIONS)

		const queryEntry = runInApp(() =>
			useQueryCache()
				.getEntries()
				.find(
					({ key }) =>
						key[0] === "generic-query" &&
						key[1] === DATA_SOURCE_ID &&
						key[2] === "queries" &&
						key[3] === "up",
				),
		)
		if (!queryEntry) {
			throw new Error("Expected to find the active query result")
		}

		seedQueryData(queryEntry.key, [seriesResult(80)])
		await flushPromises()
		expect(axisState()).toBe("81:140")

		await wrapper.setProps({
			config: {
				...config,
				queries:
					config.queries?.map((query) => ({
						...query,
						legendFormat: "{{instance}}",
					})) ?? [],
			},
		})
		await flushPromises()

		expect(axisState()).toBe("81:140")
	})

	it("draws a line chart from the returned series", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const wrapper = await mountContainer(metricConfig({ title: "Requests" }))

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["LineChart"])
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.findComponent({ name: "LineChart" }).props("title")).toBe(
			"Requests",
		)
	})

	it("remounts its chart when the active branch changes", async ({
		expect,
	}) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const wrapper = await mountContainer(metricConfig())

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["LineChart"])
		}, WAIT_FOR_OPTIONS)
		const previousChart = wrapper.findComponent({ name: "LineChart" })
			.element as Element

		useEditorStore().updateActiveBranchId(makeXid("other-branch"))
		await flushPromises()

		const currentChart = wrapper.findComponent({ name: "LineChart" })
			.element as Element
		expect(currentChart).not.toBe(previousChart)
	})

	it("draws a bar chart when that is the chosen type", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())

		const wrapper = await mountContainer(
			metricConfig({ visualizationType: GenericQueryChartType.Bar }),
		)

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["BarChart"])
		}, WAIT_FOR_OPTIONS)
	})

	it("draws a gauge when that is the chosen type", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())

		const wrapper = await mountContainer(
			metricConfig({ visualizationType: GenericQueryChartType.Gauge }),
		)

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["GaugeChart"])
		}, WAIT_FOR_OPTIONS)
	})

	it.for([
		{
			name: "line chart",
			type: GenericQueryChartType.Line,
			chart: "LineChart",
		},
		{ name: "bar chart", type: GenericQueryChartType.Bar, chart: "BarChart" },
		{ name: "gauge", type: GenericQueryChartType.Gauge, chart: "GaugeChart" },
	])(
		"passes percentage units and manual bounds to the $name",
		async ({ type, chart }, { expect }) => {
			mockEndpoint("GET", QUERY_URL, () => seriesResult())

			const config = metricConfig({
				visualizationType: type,
				unit: { type: VisualizationMiscUnit.Percent0to1, custom: null },
				axisBounds: { min: 0.25, max: 0.75 },
			})
			const wrapper = await mountContainer(config)

			await vi.waitFor(() => {
				expect(chartNames(wrapper)).toEqual([chart])
			}, WAIT_FOR_OPTIONS)

			const props = wrapper.findComponent({ name: chart }).props() as {
				unit: typeof config.unit
				axisBounds: typeof config.axisBounds
			}

			expect(props.unit).toEqual(config.unit)
			expect(props.axisBounds).toEqual(config.axisBounds)
		},
	)

	it("passes only the enabled thresholds to the chart", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const wrapper = await mountContainer(
			metricConfig({
				thresholds: [
					{ value: 10, label: "warn", color: "#ff0000" },
					{ label: "disabled", color: "#00ff00" },
				],
			}),
		)

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["LineChart"])
		}, WAIT_FOR_OPTIONS)
		expect(
			wrapper.findComponent({ name: "LineChart" }).props("thresholds"),
		).toEqual([{ value: 10, label: "warn", color: "#ff0000" }])
	})

	it("hands the chart a palette threshold colour as css", async ({
		expect,
	}) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const wrapper = await mountContainer(
			metricConfig({
				thresholds: [{ value: 10, label: "warn", color: "red" }],
			}),
		)

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["LineChart"])
		}, WAIT_FOR_OPTIONS)
		expect(
			wrapper.findComponent({ name: "LineChart" }).props("thresholds"),
		).toEqual([{ value: 10, label: "warn", color: PALETTE_RED }])
	})

	it.for([
		{
			name: "a palette base colour as css",
			input: "green",
			expected: PALETTE_GREEN,
		},
		{
			name: "a base colour saved as css as it is",
			input: "#00ff00",
			expected: "#00ff00",
		},
	])("hands the gauge $name", async ({ input, expected }, { expect }) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const wrapper = await mountContainer(
			metricConfig({
				visualizationType: GenericQueryChartType.Gauge,
				baseThresholdColor: input,
			}),
		)

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["GaugeChart"])
		}, WAIT_FOR_OPTIONS)
		expect(
			wrapper.findComponent({ name: "GaugeChart" }).props("baseThresholdColor"),
		).toBe(expected)
	})

	it("reports the error a single failing query returned", async ({
		expect,
	}) => {
		mockEndpoint("GET", QUERY_URL, (_call, event) => {
			setResponseStatus(event, 400)

			return { code: "query.error", message: "bad selector" }
		})
		const wrapper = await mountContainer(metricConfig())

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.query-error.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).not.toContain("Query 1:")
	})

	it("keeps the title on a query error", async ({ expect }) => {
		const calls = mockEndpoint("GET", QUERY_URL, (_call, event) => {
			setResponseStatus(event, 400)

			return { code: "query.error", message: "bad selector" }
		})
		const wrapper = await mountContainer(metricConfig({ title: "p99 latency" }))

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.query-error.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain("p99 latency")
		expect(calls.map((call) => call.query.q)).toEqual(["up", "up"])
	})

	it("numbers the failing query when there are several", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, (call, event) => {
			if (call.query.q === "down") {
				setResponseStatus(event, 400)

				return { code: "query.error", message: "bad selector" }
			}

			return seriesResult()
		})
		const wrapper = await mountContainer(
			metricConfig({
				queries: [
					{ name: "Query 1", query: "up", legendFormat: "" },
					{ name: "Query 2", query: "down", legendFormat: "" },
				],
			}),
		)

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.query-error.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain("Query 2:")
	})

	it("reports a failed request with the server's message", async ({
		expect,
	}) => {
		mockEndpoint("GET", QUERY_URL, (_call, event) => {
			setResponseStatus(event, 502)

			return { code: "data_source.unreachable", message: "connection refused" }
		})
		const wrapper = await mountContainer(metricConfig())

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.query-error.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain("Connection refused")
		expect(wrapper.text()).not.toContain(
			t("editor.metrics.status.no-data-loaded.title"),
		)
	})

	it("reports a failed request without a message as a failed load", async ({
		expect,
	}) => {
		mockEndpoint("GET", QUERY_URL, (_call, event) => {
			setResponseStatus(event, 500)

			return ""
		})
		const wrapper = await mountContainer(metricConfig())

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.query-error.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain(
			t("editor.metrics.status.query-error.request-failed"),
		)
	})

	it("reports data the chosen chart cannot show", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, () => ({
			status: GenericQueryResultStatus.ChartAndDataMismatch,
			data: [],
		}))

		const wrapper = await mountContainer(metricConfig())

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.invalid-data.title"),
			)
		}, WAIT_FOR_OPTIONS)
	})

	it("keeps the title on data the chosen chart cannot show", async ({
		expect,
	}) => {
		const calls = mockEndpoint("GET", QUERY_URL, () => ({
			status: GenericQueryResultStatus.ChartAndDataMismatch,
			data: [],
		}))
		const wrapper = await mountContainer(metricConfig({ title: "p99 latency" }))

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain(
				t("editor.metrics.status.invalid-data.title"),
			)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain("p99 latency")
		expect(calls.map((call) => call.query.q)).toEqual(["up", "up"])
	})

	it("leaves the title to the chart once one is drawn", async ({ expect }) => {
		const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const wrapper = await mountContainer(metricConfig({ title: "p99 latency" }))

		await vi.waitFor(() => {
			expect(chartNames(wrapper)).toEqual(["LineChart"])
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.findAllComponents({ name: "ChartTitle" })).toHaveLength(0)
		expect(calls.map((call) => call.query.q)).toEqual(["up", "up"])
	})

	it("opens the config modal from the action button", async ({ expect }) => {
		const uid = nextUid()
		const wrapper = await mountContainer(
			metricConfig({ dataSourceId: null, queries: [] }),
			{ uid: uid },
		)
		await findButtonByText(
			wrapper,
			t("editor.metrics.status.data-source-not-selected.normal-action-button"),
		).trigger("click")

		expect(useEditorStore().activeMetricBlockConfig).toBe(uid)
	})

	it("reports its loading state around a refresh", async ({ expect }) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())

		const wrapper = await mountContainer(metricConfig())

		await vi.waitFor(() => {
			expect(wrapper.emitted("loading")).toEqual([[true], [false]])
		}, WAIT_FOR_OPTIONS)
	})

	it("skips the refresh while refreshing is disabled", async ({ expect }) => {
		const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const wrapper = await mountContainer(metricConfig(), {
			disableRefresh: true,
		})

		expect(wrapper.emitted("loading")).toBeUndefined()
		expect(calls.length).toBeLessThanOrEqual(1)
	})

	it("skips the refresh for a block that is not due yet", async ({
		expect,
	}) => {
		mockEndpoint("GET", QUERY_URL, () => seriesResult())
		const uid = nextUid()
		useEditorStore().setMetricBlockNextRefreshTimestamp(uid, 60_000)
		const wrapper = await mountContainer(metricConfig(), { uid: uid })

		expect(wrapper.emitted("loading")).toBeUndefined()
	})

	describe("simulation", () => {
		it("offers to simulate a configured block that returned nothing", async ({
			expect,
		}) => {
			mockEndpoint("GET", QUERY_URL, () => ({
				status: GenericQueryResultStatus.NoData,
				data: [],
			}))

			const wrapper = await mountContainer(metricConfig())

			await vi.waitFor(() => {
				expect(wrapper.text()).toContain(
					t("editor.metrics.status.no-data-loaded.simulate-action-button"),
				)
			}, WAIT_FOR_OPTIONS)
		})

		it.for([
			{
				name: "the block has no data source",
				config: { dataSourceId: null },
			},
			{
				name: "no query has been written yet",
				config: {
					queries: [{ name: "Query 1", query: " ", legendFormat: "" }],
				},
			},
		])(
			"hides the simulate button when $name",
			async ({ config }, { expect }) => {
				mockEndpoint("GET", QUERY_URL, () => ({
					status: GenericQueryResultStatus.NoData,
					data: [],
				}))

				const wrapper = await mountContainer(metricConfig(config))

				await vi.waitFor(() => {
					expect(wrapper.text()).toContain(
						t("editor.metrics.status.no-data-loaded.title"),
					)
				}, WAIT_FOR_OPTIONS)
				expect(wrapper.text()).not.toContain(
					t("editor.metrics.status.no-data-loaded.simulate-action-button"),
				)
			},
		)

		it("hides the simulate button from a reader", async ({ expect }) => {
			useEditorMeta().setEditable(false)
			mockEndpoint("GET", QUERY_URL, () => ({
				status: GenericQueryResultStatus.NoData,
				data: [],
			}))
			const wrapper = await mountContainer(metricConfig())

			await vi.waitFor(() => {
				expect(wrapper.text()).toContain(
					t("editor.metrics.status.no-data-loaded.title"),
				)
			}, WAIT_FOR_OPTIONS)
			expect(wrapper.text()).not.toContain(
				t("editor.metrics.status.no-data-loaded.simulate-action-button"),
			)
		})

		it("asks for the default preset when the button is pressed", async ({
			expect,
		}) => {
			mockEndpoint("GET", QUERY_URL, () => ({
				status: GenericQueryResultStatus.NoData,
				data: [],
			}))
			const wrapper = await mountContainer(metricConfig())

			await vi.waitFor(() => {
				expect(wrapper.text()).toContain(
					t("editor.metrics.status.no-data-loaded.simulate-action-button"),
				)
			}, WAIT_FOR_OPTIONS)
			await findButtonByText(
				wrapper,
				t("editor.metrics.status.no-data-loaded.simulate-action-button"),
			).trigger("click")

			expect(wrapper.emitted("simulate")).toEqual([
				[MetricSimulationPreset.CPUUsage],
			])
		})

		it("asks for the preset the block kept from its last simulation", async ({
			expect,
		}) => {
			mockEndpoint("GET", QUERY_URL, () => ({
				status: GenericQueryResultStatus.NoData,
				data: [],
			}))
			const wrapper = await mountContainer(
				metricConfig({ simulationPreset: MetricSimulationPreset.ErrorRate }),
			)

			await vi.waitFor(() => {
				expect(wrapper.text()).toContain(
					t("editor.metrics.status.no-data-loaded.simulate-action-button"),
				)
			}, WAIT_FOR_OPTIONS)
			await findButtonByText(
				wrapper,
				t("editor.metrics.status.no-data-loaded.simulate-action-button"),
			).trigger("click")

			expect(wrapper.emitted("simulate")).toEqual([
				[MetricSimulationPreset.ErrorRate],
			])
		})

		// the preset stays after the simulation ends, so a preset alone does
		// not mean the block simulates
		it("queries like any block once its simulation is switched off", async ({
			expect,
		}) => {
			const uid = nextUid()
			const checks = mockEndpoint("POST", simulationCheckURL(uid), () => ({
				cleared: false,
			}))
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.HTTPLatency,
					simulationActive: false,
				}),
				{ uid: uid },
			)

			await vi.waitFor(() => {
				expect(
					wrapper.findComponent({ name: "LineChart" }).props("seriesData"),
				).toHaveLength(1)
			}, WAIT_FOR_OPTIONS)
			expect(calls.length).toBeGreaterThan(0)
			expect(simulationVisible(wrapper)).toBe(false)
			expect(checks).toHaveLength(0)
		})

		it("draws generated data without querying the data source", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.HTTPLatency,
					simulationActive: true,
				}),
			)

			expect(chartNames(wrapper)).toEqual(["LineChart"])
			expect(
				wrapper.findComponent({ name: "LineChart" }).props("seriesData"),
			).toHaveLength(3)
			expect(calls).toHaveLength(0)
		})

		it("offers to simulate from the config modal's simplified state", async ({
			expect,
		}) => {
			mockEndpoint("GET", QUERY_URL, () => ({
				status: GenericQueryResultStatus.NoData,
				data: [],
			}))
			const wrapper = await mountContainer(metricConfig(), {
				hideEmptyActionButton: true,
				simplifiedEmpty: true,
			})

			await vi.waitFor(() => {
				expect(wrapper.text()).toContain(
					t("editor.metrics.status.no-data-loaded.simulate-action-button"),
				)
			}, WAIT_FOR_OPTIONS)
			await findButtonByText(
				wrapper,
				t("editor.metrics.status.no-data-loaded.simulate-action-button"),
			).trigger("click")

			expect(wrapper.emitted("simulate")).toEqual([
				[MetricSimulationPreset.CPUUsage],
			])
		})

		it("queries normally when the stored preset is not one it knows", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(
				metricConfig({
					simulationPreset:
						"pie_of_the_day" as unknown as MetricSimulationPreset,
					simulationActive: true,
				}),
			)

			await vi.waitFor(() => {
				expect(calls.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)
			expect(simulationVisible(wrapper)).toBe(false)
		})

		// a simulation stands in for a metric that has not arrived, not
		// for a source nobody can reach
		it.for([
			{ name: "unreachable", status: DataSourceStatus.Unreachable },
			{ name: "unauthorized", status: DataSourceStatus.Unauthorized },
		])(
			"draws no simulation over a $name data source",
			async ({ status }, { expect }) => {
				mockEndpoint("GET", "/api/data-sources", () => [
					{ id: DATA_SOURCE_ID, name: "Test", status: status },
				])
				mockEndpoint("GET", QUERY_URL, () => seriesResult())

				const wrapper = await mountContainer(
					metricConfig({
						simulationPreset: MetricSimulationPreset.CPUUsage,
						simulationActive: true,
					}),
				)

				await vi.waitFor(() => {
					expect(simulationVisible(wrapper)).toBe(false)
				}, WAIT_FOR_OPTIONS)
			},
		)

		it("draws the simulation while the source answers", async ({ expect }) => {
			mockEndpoint("GET", "/api/data-sources", () => [
				{ id: DATA_SOURCE_ID, name: "Test", status: DataSourceStatus.Success },
			])
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
			)

			expect(simulationVisible(wrapper)).toBe(true)
		})

		it("draws the window the block is configured for", async ({ expect }) => {
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(
				metricConfig({
					timeRange: TimeRangePreset.Last15Minutes,
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
			)

			const series = wrapper
				.findComponent({ name: "LineChart" })
				.props("seriesData") as { data: [Date, number][] }[]
			const points = at(series, 0).data
			const first = at(points, 0)[0]
			const last = at(points, points.length - 1)[0]

			expect(last.getTime() - first.getTime()).toBeGreaterThan(13 * 60 * 1000)
			expect(last.getTime() - first.getTime()).toBeLessThanOrEqual(
				15 * 60 * 1000,
			)
			// the window ends at the present, which is what makes it slide
			expect(Date.now() - last.getTime()).toBeLessThan(60 * 1000)
		})

		it.for([
			{ type: GenericQueryChartType.Line, chart: "LineChart" },
			{ type: GenericQueryChartType.Bar, chart: "BarChart" },
			{ type: GenericQueryChartType.Gauge, chart: "GaugeChart" },
		])(
			"simulates through a $chart too",
			async ({ type, chart }, { expect }) => {
				mockEndpoint("GET", QUERY_URL, () => seriesResult())

				const wrapper = await mountContainer(
					metricConfig({
						visualizationType: type,
						simulationPreset: MetricSimulationPreset.CPUUsage,
						simulationActive: true,
					}),
				)

				expect(chartNames(wrapper)).toEqual([chart])
			},
		)

		it("reports a simulated block for every reader", async ({ expect }) => {
			useEditorMeta().setEditable(false)
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
			)

			expect(simulationVisible(wrapper)).toBe(true)
		})

		it("reports an unsimulated block as not simulating", async ({ expect }) => {
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(metricConfig())

			expect(simulationVisible(wrapper)).toBe(false)
		})

		it("asks core whether the real data has arrived", async ({ expect }) => {
			const uid = nextUid()
			const checks = mockEndpoint("POST", simulationCheckURL(uid), () => ({
				cleared: false,
			}))
			mockEndpoint("GET", QUERY_URL, () => seriesResult())

			await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
				{ uid: uid },
			)

			await vi.waitFor(() => {
				expect(checks.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)
		})

		// the check runs on its own cadence: a chart that redraws once a
		// day would otherwise keep simulating for a day after its metric
		// went live
		it("asks even when the block redraws once a day", async ({ expect }) => {
			const uid = nextUid()
			const checks = mockEndpoint("POST", simulationCheckURL(uid), () => ({
				cleared: false,
			}))
			mockEndpoint("GET", QUERY_URL, () => seriesResult())

			await mountContainer(
				metricConfig({
					refreshInterval: RefreshInterval.D1,
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
				{ uid: uid },
			)

			await vi.waitFor(() => {
				expect(checks.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)
		})

		// the block mounts before the route has published the ids, which
		// is what a page load looks like
		it("waits for the branch id rather than skipping the check", async ({
			expect,
		}) => {
			const uid = nextUid()
			const checks = mockEndpoint("POST", simulationCheckURL(uid), () => ({
				cleared: false,
			}))
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			useEditorStore().updateActiveBranchId(null)
			await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
				{ uid: uid },
			)

			expect(checks).toHaveLength(0)

			useEditorStore().updateActiveBranchId(BRANCH_ID)

			await vi.waitFor(() => {
				expect(checks.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)
		})

		it("does not ask while refreshing is disabled", async ({ expect }) => {
			const uid = nextUid()
			const checks = mockEndpoint("POST", simulationCheckURL(uid), () => ({
				cleared: false,
			}))
			await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
				{ uid: uid, disableRefresh: true },
			)

			expect(checks).toHaveLength(0)
		})

		// the query starts cold when the simulation is lifted, and the
		// empty state would otherwise flash at data that is on its way
		it("keeps drawing the generated series until the first result lands", async ({
			expect,
		}) => {
			let release!: () => void
			const answered = new Promise<void>((resolve) => {
				release = resolve
			})
			mockEndpoint("GET", QUERY_URL, async () => {
				await answered

				return seriesResult()
			})
			const config = metricConfig({
				simulationPreset: MetricSimulationPreset.HTTPLatency,
				simulationActive: true,
			})
			const wrapper = await mountContainer(config)

			await wrapper.setProps({
				config: { ...config, simulationActive: false },
			})
			await nextTick()

			expect(wrapper.text()).not.toContain(
				t("editor.metrics.status.no-data-loaded.title"),
			)
			expect(simulationVisible(wrapper)).toBe(true)
			expect(
				wrapper.findComponent({ name: "LineChart" }).props("seriesData"),
			).toHaveLength(3)

			release()

			await vi.waitFor(() => {
				expect(
					wrapper.findComponent({ name: "LineChart" }).props("seriesData"),
				).toHaveLength(1)
			}, WAIT_FOR_OPTIONS)
			expect(simulationVisible(wrapper)).toBe(false)
		})

		// a block whose queries cannot run is never answered, and holding
		// on that would draw generated data for good — with the sidebar
		// section gone, there would be nothing left to turn it off with
		it("stops drawing once cleared when the queries cannot run", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const config = metricConfig({
				queries: [
					{ name: "Query 1", query: "up", legendFormat: "" },
					{ name: "Query 2", query: "", legendFormat: "" },
				],
				simulationPreset: MetricSimulationPreset.CPUUsage,
				simulationActive: true,
			})
			const wrapper = await mountContainer(config)

			await wrapper.setProps({
				config: { ...config, simulationActive: false },
			})
			await nextTick()

			expect(simulationVisible(wrapper)).toBe(false)
			expect(calls).toHaveLength(0)
		})

		// the cache is keyed by the block's time range and not by the
		// window it resolves to, so the answer waiting after a clear was
		// taken while the metric was still missing
		it("refetches on a clear rather than trusting the cached answer", async ({
			expect,
		}) => {
			let answered = false
			const calls = mockEndpoint("GET", QUERY_URL, () => {
				if (!answered) {
					answered = true

					return { status: GenericQueryResultStatus.NoData, data: [] }
				}

				return seriesResult()
			})
			const config = metricConfig()
			// the block asks once while its metric is still missing,
			// which is the answer that gets cached
			const wrapper = await mountContainer(config)
			await vi.waitFor(() => {
				expect(calls.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)
			const asked = calls.length

			await wrapper.setProps({
				config: {
					...config,
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				},
			})
			await nextTick()
			await wrapper.setProps({
				config: { ...config, simulationActive: false },
			})

			await vi.waitFor(() => {
				expect(chartNames(wrapper)).toEqual(["LineChart"])
			}, WAIT_FOR_OPTIONS)
			expect(calls.length).toBeGreaterThan(asked)
		})

		it("swaps to real data when the backend clears the simulation", async ({
			expect,
		}) => {
			const uid = nextUid()
			mockEndpoint("POST", simulationCheckURL(uid), () => ({ cleared: true }))
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const config = metricConfig({
				simulationPreset: MetricSimulationPreset.CPUUsage,
				simulationActive: true,
			})
			const wrapper = await mountContainer(config, { uid: uid })

			expect(simulationVisible(wrapper)).toBe(true)

			// core removes the attribute on the live document, which reaches
			// the editor as a node attribute change
			await wrapper.setProps({
				config: { ...config, simulationActive: false },
			})

			await vi.waitFor(() => {
				expect(calls.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)
			expect(simulationVisible(wrapper)).toBe(false)
		})

		it("keeps drawing when the check fails", async ({ expect }) => {
			const uid = nextUid()
			mockEndpoint("POST", simulationCheckURL(uid), (_call, event) => {
				setResponseStatus(event, 500)

				return { error: "boom" }
			})

			const wrapper = await mountContainer(
				metricConfig({
					simulationPreset: MetricSimulationPreset.CPUUsage,
					simulationActive: true,
				}),
				{ uid: uid },
			)

			await vi.waitFor(() => {
				expect(chartNames(wrapper)).toEqual(["LineChart"])
			}, WAIT_FOR_OPTIONS)
		})
	})

	describe("variables", () => {
		beforeEach(() => {
			seedQueryData(VARIABLE_QUERY_KEYS.tree, variableTree())
		})
		afterEach(() => {
			vi.useRealTimers()
		})

		it("queries the window of the built-in time range it follows", async ({
			expect,
		}) => {
			// the window counts calendar days, so a week spanning a daylight
			// saving change is an hour off. This date is far from any.
			vi.useFakeTimers({ toFake: ["Date"] })
			vi.setSystemTime(new Date("2026-06-15T12:00:00Z"))
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			await mountContainer(
				metricConfig({ timeRange: METRIC_TIME_RANGE_REFERENCE }),
			)
			await vi.waitFor(() => {
				expect(calls.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)
			const { from, to } = at(calls, 0).query as { from: string; to: string }

			// the fixture's user picked the last 7 days over the default
			expect(Date.parse(to) - Date.parse(from)).toBe(7 * 24 * 60 * 60 * 1000)
		})

		it("schedules its refresh by the built-in interval it follows", async ({
			expect,
		}) => {
			vi.useFakeTimers({ toFake: ["Date"] })
			const tree = variableTree()
			const refresh = at(at(tree, 0).variables, 1)
			refresh.value = at(refresh.options, 1).id
			seedQueryData(VARIABLE_QUERY_KEYS.tree, tree)
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const uid = nextUid()
			const wrapper = await mountContainer(
				metricConfig({ refreshInterval: METRIC_REFRESH_INTERVAL_REFERENCE }),
				{ uid: uid },
			)
			await vi.waitFor(() => {
				expect(wrapper.emitted("loading")).toEqual([[true], [false]])
			}, WAIT_FOR_OPTIONS)
			const start = Date.now()

			// the user's value is one minute, where the fallback is five
			vi.setSystemTime(start + 59_000)
			expect(useEditorStore().isMetricBlockDueForRefresh(uid)).toBe(false)
			vi.setSystemTime(start + 61_000)
			expect(useEditorStore().isMetricBlockDueForRefresh(uid)).toBe(true)
		})

		it("uses a changed interval instead of waiting for the old one", async ({
			expect,
		}) => {
			vi.useFakeTimers({ toFake: ["Date"] })
			const tree = variableTree()
			const refresh = at(at(tree, 0).variables, 1)
			refresh.value = at(refresh.options, 0).id
			seedQueryData(VARIABLE_QUERY_KEYS.tree, tree)
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const uid = nextUid()
			const wrapper = await mountContainer(
				metricConfig({ refreshInterval: METRIC_REFRESH_INTERVAL_REFERENCE }),
				{ uid: uid },
			)
			await vi.waitFor(() => {
				expect(wrapper.emitted("loading")).toEqual([[true], [false]])
			}, WAIT_FOR_OPTIONS)
			const start = Date.now()

			// the saved time is five minutes away
			vi.setSystemTime(start + 60_000)
			expect(useEditorStore().isMetricBlockDueForRefresh(uid)).toBe(false)

			// changing the variable to one minute moves the deadline to one
			// minute from the change instead of leaving the old five minutes
			const nextTree = variableTree()
			const nextRefresh = at(at(nextTree, 0).variables, 1)
			nextRefresh.value = at(nextRefresh.options, 1).id
			seedQueryData(VARIABLE_QUERY_KEYS.tree, nextTree)
			await flushPromises()

			vi.setSystemTime(start + 60_000 + 59_000)
			expect(useEditorStore().isMetricBlockDueForRefresh(uid)).toBe(false)

			vi.setSystemTime(start + 60_000 + 61_000)
			expect(useEditorStore().isMetricBlockDueForRefresh(uid)).toBe(true)
		})

		it("reschedules a changed interval's deadline once the ids arrive", async ({
			expect,
		}) => {
			vi.useFakeTimers({ toFake: ["Date"] })
			const tree = variableTree()
			const refresh = at(at(tree, 0).variables, 1)
			refresh.value = at(refresh.options, 0).id
			seedQueryData(VARIABLE_QUERY_KEYS.tree, tree)
			mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const uid = nextUid()
			const store = useEditorStore()
			const wrapper = await mountContainer(
				metricConfig({ refreshInterval: METRIC_REFRESH_INTERVAL_REFERENCE }),
				{ uid: uid },
			)
			await vi.waitFor(() => {
				expect(wrapper.emitted("loading")).toEqual([[true], [false]])
			}, WAIT_FOR_OPTIONS)
			// the branch id leaves with the route while the next document loads
			store.activeBranchId = null

			// the interval changes before the id comes back, so the reset has
			// to wait for it instead of throwing
			const nextTree = variableTree()
			const nextRefresh = at(at(nextTree, 0).variables, 1)
			nextRefresh.value = at(nextRefresh.options, 1).id
			seedQueryData(VARIABLE_QUERY_KEYS.tree, nextTree)
			await flushPromises()

			store.activeBranchId = BRANCH_ID
			await flushPromises()

			// the one minute deadline starts from when the ids arrived
			const resumedAt = Date.now()
			expect(store.isMetricBlockDueForRefresh(uid)).toBe(false)

			vi.setSystemTime(resumedAt + 59_000)
			expect(store.isMetricBlockDueForRefresh(uid)).toBe(false)

			vi.setSystemTime(resumedAt + 61_000)
			expect(store.isMetricBlockDueForRefresh(uid)).toBe(true)
		})

		it("queries again when a value its queries reference changes", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			await mountContainer(
				metricConfig({
					queries: [
						{ name: "Query 1", query: 'up{env="$env"}', legendFormat: "" },
					],
				}),
			)
			await vi.waitFor(() => {
				expect(calls.length).toBeGreaterThan(0)
			}, WAIT_FOR_OPTIONS)

			const asked = calls.length
			const tree = variableTree()
			at(at(tree, 0).variables, 2).value = "staging"
			seedQueryData(VARIABLE_QUERY_KEYS.tree, tree)

			await vi.waitFor(() => {
				expect(calls.length).toBeGreaterThan(asked)
			}, WAIT_FOR_OPTIONS)
			// the query goes out as written, with the value beside it for the
			// server to substitute
			expect(calls.at(-1)?.query.q).toBe('up{env="$env"}')
			expect(calls.at(-1)?.query["var-env"]).toBe("staging")
		})

		it("keeps its answer when a value it does not reference changes", async ({
			expect,
		}) => {
			const calls = mockEndpoint("GET", QUERY_URL, () => seriesResult())
			const wrapper = await mountContainer(metricConfig())
			await vi.waitFor(() => {
				expect(wrapper.emitted("loading")).toEqual([[true], [false]])
			}, WAIT_FOR_OPTIONS)

			const asked = calls.length
			const tree = variableTree()
			at(at(tree, 0).variables, 2).value = "staging"
			seedQueryData(VARIABLE_QUERY_KEYS.tree, tree)
			await flushPromises()

			expect(calls).toHaveLength(asked)
		})
	})
})

// whether the container last reported simulated data as visible
function simulationVisible(wrapper: VueWrapper): boolean | undefined {
	return wrapper.emitted<[boolean]>("simulation-visible")?.at(-1)?.[0]
}
