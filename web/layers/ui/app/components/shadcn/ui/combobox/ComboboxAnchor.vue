<script setup lang="ts">
import type { ComboboxAnchorProps } from "reka-ui"
import type { HTMLAttributes } from "vue"
import { reactiveOmit } from "@vueuse/core"
import { ComboboxAnchor, useForwardProps } from "reka-ui"
import { cn } from "#layers/ui/app/lib/utils"

const props = defineProps<
	ComboboxAnchorProps & { class?: HTMLAttributes["class"] }
>()

const delegatedProps = reactiveOmit(props, "class")
const forwardedProps = useForwardProps(delegatedProps)
</script>
<template>
	<ComboboxAnchor
		data-slot="combobox-anchor"
		v-bind="forwardedProps"
		:class="cn('flex w-full items-center', props.class)"
	>
		<slot />
	</ComboboxAnchor>
</template>
