<script setup lang="ts">
import type { ComboboxInputEmits, ComboboxInputProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import { ComboboxInput, useForwardPropsEmits } from "reka-ui"
import { cn } from "#layers/ui/app/lib/utils"

defineOptions({
	inheritAttrs: false,
})

const props = defineProps<
	ComboboxInputProps & { class?: HTMLAttributes["class"] }
>()
const emits = defineEmits<ComboboxInputEmits>()

const delegatedProps = reactiveOmit(props, "class")
const forwarded = useForwardPropsEmits(delegatedProps, emits)
</script>
<template>
	<ComboboxInput
		data-slot="combobox-input"
		v-bind="{ ...forwarded, ...$attrs }"
		:class="
			cn(
				'w-full min-w-0 bg-transparent text-2sm outline-hidden placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:opacity-50',
				props.class,
			)
		"
	/>
</template>
