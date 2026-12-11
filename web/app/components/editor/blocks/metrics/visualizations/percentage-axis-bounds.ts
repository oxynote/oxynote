import {
	computed,
	inject,
	provide,
	shallowRef,
	watch,
	type ComputedRef,
	type InjectionKey,
	type ShallowRef,
} from "vue"
import { VisualizationMiscUnit } from "../utils"
import type { VisualizationUnit } from "../utils"

interface AxisBounds {
	min: number
	max: number
}

const STICKY_PERCENTAGE_AXIS_BOUNDS_KEY: InjectionKey<
	ShallowRef<AxisBounds | undefined>
> = Symbol("stickyPercentageAxisBounds")

export function provideStickyPercentageAxisBounds() {
	const bounds = shallowRef<AxisBounds>()
	provide(STICKY_PERCENTAGE_AXIS_BOUNDS_KEY, bounds)
	return bounds
}

interface AxisBoundsConfig {
	min?: number | null
	max?: number | null
}

function isPercentageUnit(unit: VisualizationUnit | null | undefined): boolean {
	return (
		unit === VisualizationMiscUnit.Percent0to100 ||
		unit === VisualizationMiscUnit.Percent0to1
	)
}

/**
 * Keeps automatic percentage-axis expansions for the lifetime of the
 * provided owner, or the chart when it is used without one.
 */
export function useStickyPercentageAxisBounds(
	unit: () => VisualizationUnit | null | undefined,
	configuredBounds: () => AxisBoundsConfig | undefined,
	data: () => unknown[],
	calculateBounds: (previous?: AxisBounds) => AxisBounds,
): ComputedRef<AxisBounds | undefined> {
	const rememberedBounds =
		inject(STICKY_PERCENTAGE_AXIS_BOUNDS_KEY) ?? shallowRef<AxisBounds>()

	function updateBounds() {
		if (!isPercentageUnit(unit())) {
			rememberedBounds.value = undefined
			return
		}

		rememberedBounds.value = calculateBounds(rememberedBounds.value)
	}

	// A manual-bound or unit change starts a fresh automatic range based on the
	// current data. Manual bounds themselves are always supplied to the
	// calculator and continue to take precedence over remembered bounds.
	watch(
		[unit, () => configuredBounds()?.min, () => configuredBounds()?.max],
		() => {
			rememberedBounds.value = undefined
			updateBounds()
		},
		{ flush: "sync" },
	)

	watch(data, updateBounds, { immediate: true })

	return computed(() =>
		isPercentageUnit(unit())
			? calculateBounds(rememberedBounds.value)
			: undefined,
	)
}
