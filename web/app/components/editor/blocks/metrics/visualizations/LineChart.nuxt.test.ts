import { enableAutoUnmount } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, vi } from "vitest"
import LineChart from "./LineChart.vue"
import ChartTitle from "./ChartTitle.vue"
import {
	chartOption,
	chartSeries,
	clickChart,
	mountChart,
	tooltipParam,
} from "./test-helpers"
import { stubChartColorContext } from "../test-helpers"
import { VisualizationDataUnit } from "../utils"
import type { MultipleLineChartData } from "."

// what the stand-in chart hands the tooltip slot, and the actions the
// component dispatches on it
const echarts = vi.hoisted(() => ({
	tooltipParams: [] as unknown[],
	dispatchAction: vi.fn(),
	containPixel: vi.fn(),
}))

// echarts draws onto a canvas happy-dom does not implement; the option
// the component builds is the whole contract under test, plus the
// tooltip it renders for the hovered instant
vi.mock("vue-echarts", async () => {
	const { defineComponent, h } = await import("vue")

	return {
		default: defineComponent({
			name: "VChart",
			props: { option: { type: Object, required: true } },
			setup: (_props, { slots, expose }) => {
				expose({
					dispatchAction: echarts.dispatchAction,
					containPixel: echarts.containPixel,
				})

				return () => h("div", slots.tooltip?.(echarts.tooltipParams))
			},
		}),
	}
})

const SERIES: MultipleLineChartData = [
	{
		name: "web-1",
		data: [
			[new Date("2026-01-01T00:00:00Z"), 1],
			[new Date("2026-01-01T00:01:00Z"), 3],
		],
	},
	{
		name: "web-2",
		data: [[new Date("2026-01-01T00:00:00Z"), 2]],
	},
]

// local-time components keep the x-axis expectations timezone-independent
const DAY_SERIES: MultipleLineChartData = [
	{
		name: "web-1",
		data: [
			[new Date(2026, 9, 28, 14), 1],
			[new Date(2026, 9, 29, 14), 3],
		],
	},
]

function mountLine(props: Record<string, unknown> = {}) {
	return mountChart(LineChart, {
		seriesData: SERIES,
		unit: { type: null, custom: null },
		...props,
	})
}

// chartStyles paints colours onto a canvas, so every mount needs the
// stand-in context installed first
describe("<LineChart>", { concurrent: false }, () => {
	// a chart listens on the document for the keys and presses that let go
	// of a pinned tooltip, so each one is taken down before the next test
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		stubChartColorContext()
		echarts.tooltipParams = []
		echarts.dispatchAction.mockReset()
		echarts.containPixel.mockReset()
		echarts.containPixel.mockReturnValue(true)
	})

	it("draws one line per series", async ({ expect }) => {
		const wrapper = await mountLine()
		const option = chartOption(wrapper)

		expect(option.series).toHaveLength(2)
		expect(option.series?.map((series) => series.name)).toEqual([
			"web-1",
			"web-2",
		])
		expect(chartSeries(option).type).toBe("line")
		expect(chartSeries(option).data).toEqual(
			SERIES[0]?.data.map(([time, value]) => ({
				name: String(time.getTime()),
				value: [time, value],
			})),
		)
	})

	it("draws nothing for an empty result", async ({ expect }) => {
		const wrapper = await mountLine({ seriesData: [] })

		expect(chartOption(wrapper).series).toEqual([])
	})

	// expected lists the indexes of the points that get a dot
	it.for<{
		name: string
		input: (number | null)[]
		expected: number[]
	}>([
		{
			name: "shows a dot for a series of one sample",
			input: [5],
			expected: [0],
		},
		{
			name: "shows a dot for a point between two gaps",
			input: [null, 5, null],
			expected: [1],
		},
		{
			name: "shows a dot for a first point followed by a gap",
			input: [5, null, 7, 8],
			expected: [0],
		},
		{
			name: "shows a dot for a last point after a gap",
			input: [3, 4, null, 5],
			expected: [3],
		},
		{ name: "shows no dot on a joined line", input: [3, 4, 5], expected: [] },
		{
			name: "joins a point to neighbours whose value is zero",
			input: [0, 5, 0],
			expected: [],
		},
		{
			name: "shows a dot for each lone point when two gaps follow each other",
			input: [3, null, null, 5],
			expected: [0, 3],
		},
	])("$name", async ({ input, expected }, { expect }) => {
		const data = minuteData(input)
		const wrapper = await mountLine({ seriesData: [{ name: "web-1", data }] })

		expect(chartSeries(chartOption(wrapper)).data).toEqual(
			data.map(([time, value], i) => ({
				name: String(time.getTime()),
				value: [time, value],
				...(expected.includes(i) ? { symbol: "circle", symbolSize: 4 } : {}),
			})),
		)
	})

	it("hides the title area when there is no title", async ({ expect }) => {
		const wrapper = await mountLine()

		expect(wrapper.findComponent(ChartTitle).exists()).toBe(false)
	})

	it("shows the title it was given", async ({ expect }) => {
		const wrapper = await mountLine({ title: "Requests" })

		expect(wrapper.findComponent(ChartTitle).text()).toBe("Requests")
	})

	it("moves the title and the plot down by the offset it was given", async ({
		expect,
	}) => {
		const moved = await mountLine({ title: "Requests", titleOffsetTop: 6.5 })
		const kept = await mountLine({ title: "Requests" })

		expect(moved.findComponent(ChartTitle).props("offsetTop")).toBe(6.5)
		expect(kept.findComponent(ChartTitle).props("offsetTop")).toBeUndefined()
		expect(chartOption(moved).grid.top).toBe(chartOption(kept).grid.top + 6.5)
	})

	it("leaves room above the plot for a title", async ({ expect }) => {
		const withTitle = await mountLine({ title: "Requests" })
		const withoutTitle = await mountLine()

		expect(chartOption(withTitle).grid.top).toBeGreaterThan(
			chartOption(withoutTitle).grid.top,
		)
	})

	it("keeps the legend hidden unless it is asked for", async ({ expect }) => {
		const wrapper = await mountLine()

		expect(chartOption(wrapper).legend.show).toBeFalsy()
	})

	it("lists every series in the legend", async ({ expect }) => {
		const wrapper = await mountLine({ showLegend: true })
		const option = chartOption(wrapper)

		expect(option.legend.show).toBe(true)
		expect(option.legend.data).toEqual(["web-1", "web-2"])
		expect(option.grid.bottom).toBeGreaterThan(10)
	})

	it("rounds the ends and corners of each line", async ({ expect }) => {
		const wrapper = await mountLine()
		const lineStyle = chartSeries(chartOption(wrapper)).lineStyle

		expect(lineStyle?.cap).toBe("round")
		expect(lineStyle?.join).toBe("round")
	})

	it("animates by default", async ({ expect }) => {
		const wrapper = await mountLine()

		expect(chartSeries(chartOption(wrapper)).animation).toBe(true)
	})

	it("holds the animation still when asked to", async ({ expect }) => {
		const wrapper = await mountLine({ disableAnimation: true })

		expect(chartSeries(chartOption(wrapper)).animation).toBe(false)
	})

	it("marks each threshold on the first series only", async ({ expect }) => {
		const wrapper = await mountLine({
			thresholds: [{ value: 2, color: "#ff0000", label: "warn" }],
		})
		const option = chartOption(wrapper)

		expect(chartSeries(option).markLine?.data).toEqual([
			expect.objectContaining({ yAxis: 2 }),
		])
		expect(chartSeries(option).markLine?.data[0]?.label.show).toBe(true)
		expect(chartSeries(option).markLine?.data[0]?.label.formatter).toBe("warn")
		expect(chartSeries(option, 1).markLine).toBeUndefined()
	})

	it("leaves an unlabelled threshold line unlabelled", async ({ expect }) => {
		const wrapper = await mountLine({
			thresholds: [{ value: 2, color: "#ff0000" }],
		})

		expect(
			chartSeries(chartOption(wrapper)).markLine?.data[0]?.label.show,
		).toBe(false)
	})

	it("marks nothing when there are no thresholds", async ({ expect }) => {
		const wrapper = await mountLine()

		expect(chartSeries(chartOption(wrapper)).markLine?.data).toEqual([])
	})

	it("honours the axis bounds the config fixes", async ({ expect }) => {
		const wrapper = await mountLine({ axisBounds: { min: -5, max: 50 } })
		const option = chartOption(wrapper)

		expect(option.yAxis.min).toBe(-5)
		expect(option.yAxis.max).toBe(50)
	})

	it("labels the value axis in the configured unit", async ({ expect }) => {
		const wrapper = await mountLine({
			unit: { type: VisualizationDataUnit.Bytes, custom: null },
			decimals: 0,
		})
		const label = chartOption(wrapper).yAxis.axisLabel.formatter

		expect(label(1024)).toBe("1 KB")
	})

	it("labels the time axis by hour between midnights", async ({ expect }) => {
		const wrapper = await mountLine({ seriesData: DAY_SERIES })
		const label = chartOption(wrapper).xAxis.axisLabel.formatter

		expect(label(new Date(2026, 9, 28, 18).getTime())).toBe("18:00")
		expect(label(new Date(2026, 9, 29).getTime())).toBe("Oct 29")
	})

	it("bounds the time axis to the time range", async ({ expect }) => {
		const from = new Date(2026, 9, 28, 12)
		const to = new Date(2026, 9, 28, 15)
		const wrapper = await mountLine({ timeRange: { from: from, to: to } })
		const xAxis = chartOption(wrapper).xAxis

		expect(xAxis.min).toBe(from.getTime())
		expect(xAxis.max).toBe(to.getTime())
	})

	it("fits the time axis to the data without a time range", async ({
		expect,
	}) => {
		const wrapper = await mountLine()
		const xAxis = chartOption(wrapper).xAxis

		expect(xAxis.min).toBeUndefined()
		expect(xAxis.max).toBeUndefined()
	})

	describe("tooltip", () => {
		it("stays inside the chart", async ({ expect }) => {
			const wrapper = await mountLine()
			const tooltip = chartOption(wrapper).tooltip

			expect(tooltip.confine).toBe(true)
			expect(tooltip.appendTo).toBeUndefined()
			expect(tooltip.className?.split(" ")).toContain("max-w-full")
		})

		it("lists the series from the highest value down", async ({ expect }) => {
			echarts.tooltipParams = [
				tooltipParam("web-1", 1, 0),
				tooltipParam("web-2", 2, 1),
			]
			const wrapper = await mountLine()
			const text = wrapper.text()

			expect(text.indexOf("web-2")).toBeLessThan(text.indexOf("web-1"))
		})

		it("stays at the clicked instant so its list can be scrolled", async ({
			expect,
		}) => {
			const wrapper = await mountLine()
			await clickChart(wrapper)

			expect(chartOption(wrapper).tooltip.triggerOn).toBe("none")
			expect
				.soft(echarts.dispatchAction.mock.calls)
				.toEqual([[{ type: "showTip", x: 120, y: 40 }]])
		})
	})
})

function minuteData(values: (number | null)[]): [Date, number | null][] {
	return values.map((value, i) => [new Date(Date.UTC(2026, 0, 1, 0, i)), value])
}
