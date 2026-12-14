<script setup lang="ts">
import type { ComboboxGroupProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import { ComboboxGroup, ComboboxLabel } from "reka-ui"

const props = defineProps<
	ComboboxGroupProps & {
		class?: HTMLAttributes["class"]
		heading?: string
	}
>()

const delegatedProps = reactiveOmit(props, "class", "heading")
</script>
<template>
	<ComboboxGroup
		data-slot="combobox-group"
		v-bind="delegatedProps"
		:class="props.class"
	>
		<ComboboxLabel
			v-if="props.heading"
			data-slot="combobox-label"
			class="px-2 py-1.5 text-xs font-medium text-muted-foreground"
		>
			{{ props.heading }}
		</ComboboxLabel>
		<slot />
	</ComboboxGroup>
</template>
