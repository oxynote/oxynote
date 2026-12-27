<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"

const props = defineProps<{
	label: string
	value: string
	active: boolean
}>()
</script>
<template>
	<ShadcnUiButton variant="outline" size="2sm" class="font-normal">
		<span class="text-muted-foreground">{{ props.label }}</span>
		<span :class="cn('max-w-40 truncate', props.active && 'font-medium')">
			{{ props.value }}
		</span>
		<Icon
			name="mingcute:down-line"
			class="size-3.5 shrink-0 text-muted-foreground"
		/>
	</ShadcnUiButton>
</template>
