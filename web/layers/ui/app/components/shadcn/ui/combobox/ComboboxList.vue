<script setup lang="ts">
import type { ComboboxContentEmits, ComboboxContentProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import {
	ComboboxContent,
	ComboboxPortal,
	ComboboxViewport,
	useForwardPropsEmits,
} from "reka-ui"
import { cn } from "#layers/ui/app/lib/utils"

const props = withDefaults(
	defineProps<
		ComboboxContentProps & {
			class?: HTMLAttributes["class"]
			insideModal?: boolean
			insideSheet?: boolean
		}
	>(),
	{
		position: "popper",
		align: "start",
		sideOffset: 4,
	},
)
const emits = defineEmits<ComboboxContentEmits>()

const delegatedProps = reactiveOmit(
	props,
	"class",
	"insideModal",
	"insideSheet",
)
const forwarded = useForwardPropsEmits(delegatedProps, emits)
</script>
<template>
	<ComboboxPortal>
		<ComboboxContent
			data-slot="combobox-list"
			v-bind="forwarded"
			:class="
				cn(
					'z-dropdown w-(--reka-combobox-trigger-width) min-w-[8rem] overflow-hidden rounded-lg border bg-popover p-1 text-popover-foreground shadow-md data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:animate-in data-[state=open]:fade-in-0',
					props.insideModal && 'z-[calc(theme(zIndex.modal)+5)]!',
					props.insideSheet && 'z-[calc(theme(zIndex.sheet)+5)]!',
					props.class,
				)
			"
		>
			<ComboboxViewport
				class="max-h-[min(16rem,var(--reka-combobox-content-available-height))]"
			>
				<slot />
			</ComboboxViewport>
		</ComboboxContent>
	</ComboboxPortal>
</template>
