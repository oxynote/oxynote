<script setup lang="ts">
import type { ComboboxEmptyProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import { ComboboxEmpty } from "reka-ui"
import { cn } from "#layers/ui/app/lib/utils"

const props = defineProps<
	ComboboxEmptyProps & { class?: HTMLAttributes["class"] }
>()

const delegatedProps = reactiveOmit(props, "class")
</script>
<template>
	<ComboboxEmpty
		data-slot="combobox-empty"
		v-bind="delegatedProps"
		:class="cn('px-2 py-1.25 text-xs text-muted-foreground', props.class)"
	>
		<slot />
	</ComboboxEmpty>
</template>
