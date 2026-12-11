import { describe, it } from "vitest"
import {
	buildConfigFromNodeAttrs,
	defaultMetricConfig,
	LEGEND_LABEL_NAME,
	legendLabelStart,
	metricQueryRequestConfigMatches,
	MetricSimulationPreset,
	requestErrorMessage,
	VisualizationDataUnit,
	VisualizationTimeUnit,
} from "./utils"
import { RefreshInterval, TimeRangePreset } from "~/utils/time-range"
import {
	METRIC_REFRESH_INTERVAL_REFERENCE,
	METRIC_TIME_RANGE_REFERENCE,
} from "~/utils/variable"

describe("metricQueryRequestConfigMatches", () => {
	const effective = {
		queries: [{ name: "Query 1", query: "up", legendFormat: "" }],
		timeRange: TimeRangePreset.Last5Minutes,
		visualizationType: GenericQueryChartType.Line,
	}

	it("matches the effective request fields", ({ expect }) => {
		expect(
			metricQueryRequestConfigMatches(
				{
					...effective,
					queries: [
						{
							name: "Requests",
							query: "up",
							legendFormat: "{{job}}",
						},
					],
				},
				effective,
			),
		).toBe(true)
	})

	it.for([
		{
			name: "query text",
			requested: {
				...effective,
				queries: [{ name: "Query 1", query: "rate", legendFormat: "" }],
			},
		},
		{
			name: "time range",
			requested: { ...effective, timeRange: TimeRangePreset.Last1Hour },
		},
		{
			name: "chart type",
			requested: {
				...effective,
				visualizationType: GenericQueryChartType.Gauge,
			},
		},
	])("rejects changed $name", ({ requested }, { expect }) => {
		expect(metricQueryRequestConfigMatches(requested, effective)).toBe(false)
	})
})

describe("defaultMetricConfig", () => {
	it("returns a config that follows the built-in time range and refresh variables", ({
		expect,
	}) => {
		expect(defaultMetricConfig()).toEqual({
			title: "",
			dataSourceId: null,
			visualizationType: GenericQueryChartType.Line,
			queries: [{ name: "Query 1", query: "", legendFormat: "" }],
			timeRange: METRIC_TIME_RANGE_REFERENCE,
			refreshInterval: METRIC_REFRESH_INTERVAL_REFERENCE,
			thresholds: null,
			baseThresholdColor: "green",
			decimals: null,
			unit: { type: null, custom: null },
			axisBounds: { min: null, max: null },
			simulationPreset: null,
			simulationActive: false,
		})
	})

	it("returns a fresh object graph on every call", ({ expect }) => {
		const first = defaultMetricConfig()
		const second = defaultMetricConfig()

		expect(first).not.toBe(second)
		expect(first.queries).not.toBe(second.queries)
		expect(first.unit).not.toBe(second.unit)
		expect(first.axisBounds).not.toBe(second.axisBounds)
	})
})

describe("buildConfigFromNodeAttrs", () => {
	it("maps a legacy config blob, translating the old type field", ({
		expect,
	}) => {
		const config = buildConfigFromNodeAttrs({
			config: {
				title: "CPU",
				dataSourceId: "ds-1",
				type: GenericQueryChartType.Line,
				queries: [{ name: "Query 1", query: "up", legendFormat: "" }],
				timeRange: TimeRangePreset.Last1Hour,
				refreshInterval: RefreshInterval.M1,
				thresholds: [{ value: 10, label: "warn", color: "#f00" }],
				baseThresholdColor: "#00f",
				decimals: 2,
				unit: { type: VisualizationTimeUnit.Seconds, custom: null },
				axisBounds: { min: 0, max: 100 },
			},
		})

		expect(config).toEqual({
			title: "CPU",
			dataSourceId: "ds-1",
			visualizationType: GenericQueryChartType.Line,
			queries: [{ name: "Query 1", query: "up", legendFormat: "" }],
			timeRange: TimeRangePreset.Last1Hour,
			refreshInterval: RefreshInterval.M1,
			thresholds: [{ value: 10, label: "warn", color: "#f00" }],
			baseThresholdColor: "#00f",
			decimals: 2,
			unit: { type: VisualizationTimeUnit.Seconds, custom: null },
			axisBounds: { min: 0, max: 100 },
			simulationPreset: null,
			simulationActive: false,
		})
	})

	it("falls back to visualizationType when the legacy blob has no type field", ({
		expect,
	}) => {
		const config = buildConfigFromNodeAttrs({
			config: { visualizationType: GenericQueryChartType.Gauge },
		})

		expect(config.visualizationType).toBe(GenericQueryChartType.Gauge)
	})

	it("fills defaults for fields the legacy blob is missing", ({ expect }) => {
		expect(buildConfigFromNodeAttrs({ config: {} })).toEqual({
			title: "",
			dataSourceId: null,
			visualizationType: GenericQueryChartType.Line,
			queries: null,
			timeRange: null,
			refreshInterval: null,
			thresholds: null,
			baseThresholdColor: "",
			decimals: null,
			unit: { type: null, custom: null },
			axisBounds: { min: null, max: null },
			simulationPreset: null,
			simulationActive: false,
		})
	})

	it("assembles the config from flat node attributes", ({ expect }) => {
		const config = buildConfigFromNodeAttrs({
			title: "Memory",
			dataSourceId: "ds-2",
			visualizationType: GenericQueryChartType.Bar,
			queries: [{ name: "Query 1", query: "mem", legendFormat: "{{job}}" }],
			timeRange: TimeRangePreset.Last30Days,
			refreshInterval: RefreshInterval.H1,
			thresholds: [{ value: 5 }],
			baseThresholdColor: "#0f0",
			decimals: 0,
			unitType: VisualizationDataUnit.Megabytes,
			unitCustom: "reqs",
			axisBoundsMin: -1,
			axisBoundsMax: 1,
		})

		expect(config).toEqual({
			title: "Memory",
			dataSourceId: "ds-2",
			visualizationType: GenericQueryChartType.Bar,
			queries: [{ name: "Query 1", query: "mem", legendFormat: "{{job}}" }],
			timeRange: TimeRangePreset.Last30Days,
			refreshInterval: RefreshInterval.H1,
			thresholds: [{ value: 5 }],
			baseThresholdColor: "#0f0",
			decimals: 0,
			unit: { type: VisualizationDataUnit.Megabytes, custom: "reqs" },
			axisBounds: { min: -1, max: 1 },
			simulationPreset: null,
			simulationActive: false,
		})
	})

	it("reads the simulation preset from the flat attribute", ({ expect }) => {
		expect(
			buildConfigFromNodeAttrs({
				simulationPreset: MetricSimulationPreset.HTTPLatency,
			}).simulationPreset,
		).toBe(MetricSimulationPreset.HTTPLatency)
	})

	it.for([
		{ name: "a set flag", input: true, expected: true },
		{ name: "a cleared flag", input: false, expected: false },
		{
			name: "a block saved before the flag existed",
			input: undefined,
			expected: false,
		},
		{ name: "a flag that is not a boolean", input: "true", expected: false },
	])(
		"reads $name as simulating: $expected",
		({ input, expected }, { expect }) => {
			expect(
				buildConfigFromNodeAttrs({
					simulationPreset: MetricSimulationPreset.HTTPLatency,
					simulationActive: input,
				}).simulationActive,
			).toBe(expected)
		},
	)

	it("fills defaults when there are no attributes at all", ({ expect }) => {
		expect(buildConfigFromNodeAttrs({})).toEqual({
			title: "",
			dataSourceId: null,
			visualizationType: GenericQueryChartType.Line,
			queries: null,
			timeRange: null,
			refreshInterval: null,
			thresholds: null,
			baseThresholdColor: "",
			decimals: null,
			unit: { type: null, custom: null },
			axisBounds: { min: null, max: null },
			simulationPreset: null,
			simulationActive: false,
		})
	})
})

describe("requestErrorMessage", () => {
	it.for([
		{
			name: "returns the message the server sent with the error",
			input: { data: { code: "internal", message: "connection refused" } },
			expected: "connection refused",
		},
		{
			name: "returns null for an error the server sent no message with",
			input: { data: { code: "internal" } },
			expected: null,
		},
		{
			name: "returns null for an empty message",
			input: { data: { message: "" } },
			expected: null,
		},
		{
			name: "returns null for an error without a response body",
			input: { data: "" },
			expected: null,
		},
		{
			name: "returns null for something that is not an error object",
			input: "network down",
			expected: null,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(requestErrorMessage(input)).toBe(expected)
	})
})

describe("legendLabelStart", () => {
	it.for<{ name: string; text: string; expected: string }>([
		{ name: "a plain name", text: "{{inst", expected: "inst" },
		{ name: "a dotted name", text: "{{service.na", expected: "service.na" },
		{ name: "a name with a colon", text: "{{job:rate", expected: "job:rate" },
		{ name: "nothing typed yet", text: "{{", expected: "" },
		{
			name: "text before the braces",
			text: "rps {{service.na",
			expected: "service.na",
		},
		{
			name: "a space after the braces",
			text: "{{ service.na",
			expected: "service.na",
		},
	])("finds the start of $name", ({ text, expected }, { expect }) => {
		const open = text.lastIndexOf("{{")
		const start = legendLabelStart(text, open, text.length)

		expect(text.slice(start)).toBe(expected)
	})
})

describe("LEGEND_LABEL_NAME", () => {
	it.for(["instance", "__name__", "job:rate", "service.name", "k8s.pod.name"])(
		"matches %s as one name",
		(name, { expect }) => {
			expect(name.match(LEGEND_LABEL_NAME)?.[0]).toBe(name)
		},
	)
})
