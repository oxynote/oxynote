<script setup lang="ts">
import type { ComboboxItemEmits, ComboboxItemProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import { ComboboxItem, useForwardPropsEmits } from "reka-ui"
import { cn } from "#layers/ui/app/lib/utils"

const props = defineProps<
	ComboboxItemProps & { class?: HTMLAttributes["class"] }
>()
const emits = defineEmits<ComboboxItemEmits>()

const delegatedProps = reactiveOmit(props, "class")
const forwarded = useForwardPropsEmits(delegatedProps, emits)
</script>
<template>
	<ComboboxItem
		data-slot="combobox-item"
		v-bind="forwarded"
		:class="
			cn(
				'relative flex cursor-pointer items-center gap-1.5 rounded px-2 py-1.25 text-2sm outline-hidden select-none active:bg-accent data-[disabled]:pointer-events-none data-[disabled]:opacity-50 data-[highlighted]:bg-accent/50 data-[highlighted]:text-accent-foreground',
				props.class,
			)
		"
	>
		<slot />
	</ComboboxItem>
</template>
