<script lang="ts" setup>
import { use } from "echarts/core"
import { CanvasRenderer } from "echarts/renderers"
import { LineChart as EChartsLineChart } from "echarts/charts"
import {
	TooltipComponent,
	LegendComponent,
	GridComponent,
	MarkLineComponent,
} from "echarts/components"
import VChart from "vue-echarts"
import ChartTitle from "./ChartTitle.vue"
import type { ComposeOption } from "echarts/core"
import type { LineSeriesOption } from "echarts/charts"
import type {
	TooltipComponentOption,
	LegendComponentOption,
	GridComponentOption,
	MarkLineComponentOption,
} from "echarts/components"
import { chartStyles } from "~/assets/css"
import {
	calculateYAxisBounds,
	installSoloLegendBehavior,
	xAxisLabelFormatter,
	yAxisLabelFormatter,
	type LegendSelectChangedPayload,
	type LineChartThreshold,
	type MultipleLineChartData,
} from "."
import type { VisualizationUnit } from "../utils"
import ChartTooltip from "./ChartTooltip.vue"
import { useTooltipPin } from "./tooltip-pin"

// Register ECharts modules
use([
	CanvasRenderer,
	EChartsLineChart,
	TooltipComponent,
	LegendComponent,
	GridComponent,
	MarkLineComponent,
])

// Define the option type
type ECOption = ComposeOption<
	| LineSeriesOption
	| TooltipComponentOption
	| LegendComponentOption
	| GridComponentOption
	| MarkLineComponentOption
>

const props = defineProps<{
	title?: string
	titleRightPadding?: number
	titleOffsetTop?: number
	seriesData: MultipleLineChartData
	unit: {
		type?: VisualizationUnit | null
		custom?: string | null
	}
	decimals?: number | null
	showLegend?: boolean
	thresholds?: LineChartThreshold[]
	axisBounds?: { min?: number | null; max?: number | null }
	timeRange?: { from: Date; to: Date }
	disableAnimation?: boolean
}>()

const containerElem = useTemplateRef<HTMLDivElement>("chart-container")
const chartElem = useTemplateRef<InstanceType<typeof VChart>>("chart")
useChartSize(containerElem, chartElem, () => option.value)
const { color } = useAppearance()
const { browserType } = useDetectHost()
const tooltipPin = useTooltipPin(chartElem, containerElem)

const themeVersion = ref(0)
watch(
	() => color.value.theme,
	async () => {
		// track theme changes with nextTick/setTimeout to ensure CSS
		// variables are applied
		await nextTick()
		setTimeout(() => {
			themeVersion.value++
		}, 30)
	},
)

const option = computed<ECOption>(() => {
	// Access themeVersion to trigger recompute after CSS variables are updated
	// eslint-disable-next-line @typescript-eslint/no-unused-expressions
	themeVersion.value

	// Spread to access all nested fields for reactivity tracking
	// (they're used inside formatter callbacks which Vue can't track)
	const unit: typeof props.unit = { ...props.unit }
	const decimals = props.decimals ?? null

	const st = chartStyles()

	return {
		color: st.dataColors,
		tooltip: {
			show: true,
			trigger: "axis",
			axisPointer: {
				type: "line",
				snap: true,
				lineStyle: {
					color: st.lineChart.tooltipLine,
					width: 1,
					type: "dashed",
				},
				z: 2,
				animationDuration: 200,
			},
			transitionDuration: 0.2,
			backgroundColor: st.lineChart.tooltipBackground,
			borderColor: st.lineChart.tooltipBorder,
			borderWidth: 1,
			padding: 0,
			...tooltipPin.tooltipOption.value,
		},
		legend: {
			show: props.showLegend,
			type: "scroll",
			data: props.seriesData.map((s) => s.name),
			bottom: 10,
			left: 18,
			padding: [0, 10, 0, 0],
			itemGap: 10,
			textStyle: {
				fontSize: 11, // text-2xs
				lineHeight: 13,
				fontWeight: "normal",
				fontFamily: st.fontFamily,
				color: st.lineChart.text,
			},
			icon: "roundRect",
			itemWidth: 12,
			itemHeight: 5,
			inactiveColor: st.lineChart.mutedText,
			pageButtonItemGap: 0,
			pageTextStyle: {
				fontSize: 11, // text-2xs
				lineHeight: 13,
				fontWeight: "normal",
				fontFamily: st.fontFamily,
				color: st.lineChart.text,
			},
			pageIcons: {
				horizontal: [st.lineChart.leftArrow, st.lineChart.rightArrow],
			},
			pageIconSize: 9,
			pageIconColor: st.lineChart.legendScrollButton,
			pageIconInactiveColor: st.lineChart.legendScrollButtonInactive,
		},
		grid: {
			left: 10,
			right: 12,
			bottom: props.showLegend ? 30 : 10,
			top: (props.title ? 40 : 10) + (props.titleOffsetTop ?? 0),
			outerBoundsMode: "same",
			outerBoundsContain: "axisLabel",
		},
		xAxis: {
			type: "time",
			min: props.timeRange?.from.getTime(),
			max: props.timeRange?.to.getTime(),
			axisTick: {
				show: false,
			},
			axisLine: {
				show: false,
			},
			splitLine: {
				show: false,
			},
			axisLabel: {
				show: true,
				hideOverlap: true,
				margin: 6,
				fontSize: 11, // text-2xs
				lineHeight: 13,
				fontWeight: "normal",
				fontFamily: st.fontFamily,
				color: st.lineChart.text,
				formatter: xAxisLabelFormatter(props.seriesData, props.timeRange),
			},
		},
		yAxis: {
			type: "value",
			...calculateYAxisBounds(
				props.seriesData,
				props.thresholds,
				0.1,
				props.axisBounds,
			),
			axisTick: {
				show: false,
			},
			axisLine: {
				show: false,
			},
			splitLine: {
				show: true,
				lineStyle: {
					type: "solid",
					color: st.lineChart.gridLine,
				},
			},
			axisLabel: {
				show: true,
				margin: 6,
				fontSize: 11, // text-2xs
				lineHeight: 13,
				fontWeight: "normal",
				fontFamily: st.fontFamily,
				color: st.lineChart.text,
				formatter: (value: number) =>
					yAxisLabelFormatter(unit, value, decimals),
			},
		},
		series: props.seriesData.map((s, index) => ({
			z: 5,
			name: s.name,
			type: "line" as const,
			animation: !props.disableAnimation,
			// echarts pairs old and new points by name, or by index when they
			// have none. Naming each by its time keeps a refresh that slides
			// the window from morphing points through their neighbours' values.
			data: s.data.map(([time, value], index) => {
				const res = {
					name: String(time.getTime()),
					value: [time, value],
				}

				// a point with no value on either side has no line to be part
				// of, so it would draw nothing. A dot shows it instead.
				const previousValue = s.data[index - 1]?.[1]
				const nextValue = s.data[index + 1]?.[1]

				if (value != null && previousValue == null && nextValue == null) {
					return { ...res, symbol: "circle", symbolSize: 4 }
				}

				return res
			}),
			smooth: false,
			symbol: "none",
			lineStyle: {
				cap: "round" as const,
				join: "round" as const,
			},
			emphasis: {
				// safari's canvas implementation mishandles globalAlpha during
				// emphasis/blur transitions, causing lines to disappear
				focus: browserType.value === HostBrowserType.Safari ? "none" : "series",
				disabled: browserType.value === HostBrowserType.Safari,
			},
			markLine:
				index === 0
					? {
							silent: true,
							symbol: "none",
							z: 100,
							animation: !props.disableAnimation,
							label: {
								distance: [0, 4],
							},
							emphasis: {
								disabled: true,
							},
							data: (props.thresholds ?? []).map((t) => ({
								yAxis: t.value,
								lineStyle: {
									color: t.color,
									type: [8, 6] as [number, number],
									width: 1,
									opacity: 1,
								},
								label: {
									show: !!t.label,
									formatter: t.label,
									position: "insideStartTop" as const,
									color: t.color,
									fontSize: 11,
									lineHeight: 13,
									fontWeight: "normal" as const,
									fontFamily: st.fontFamily,
								},
							})),
						}
					: undefined,
		})),
	}
})
const legendHandler = computed(() => {
	if (!chartElem.value) {
		return () => {
			// no-op until the chart element is mounted
		}
	}

	return installSoloLegendBehavior(chartElem.value)
})
</script>
<template>
	<div ref="chart-container" class="relative size-full">
		<VChart
			ref="chart"
			class="size-full"
			:option="option"
			@legendselectchanged="
				(p: unknown) => legendHandler(p as LegendSelectChangedPayload)
			"
			@zr:click="tooltipPin.togglePin"
		>
			<template #tooltip="params">
				<ChartTooltip
					:params="params"
					:unit="props.unit"
					:decimals="props.decimals"
					:pinned="tooltipPin.pinned.value"
				/>
			</template>
		</VChart>
		<ChartTitle
			v-if="props.title"
			:title="props.title"
			:right-padding="props.titleRightPadding"
			:offset-top="props.titleOffsetTop"
		/>
	</div>
</template>
