import { computed, shallowRef, watch, type ComputedRef } from "vue"
import { VisualizationMiscUnit } from "../utils"
import type { VisualizationUnit } from "../utils"

interface AxisBounds {
	min: number
	max: number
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
 * Keeps automatic percentage-axis expansions for the lifetime of a chart.
 * Remounting the chart (for example, when its document or branch changes)
 * starts again from the percentage defaults.
 */
export function useStickyPercentageAxisBounds(
	unit: () => VisualizationUnit | null | undefined,
	configuredBounds: () => AxisBoundsConfig | undefined,
	data: () => unknown[],
	calculateBounds: (previous?: AxisBounds) => AxisBounds,
): ComputedRef<AxisBounds | undefined> {
	const rememberedBounds = shallowRef<AxisBounds>()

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
