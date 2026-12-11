<script lang="ts" setup>
const props = defineProps<{
	count?: number
}>()
</script>
<template>
	<div class="mb-2 flex items-center justify-between gap-2">
		<h3
			class="flex items-center gap-1.5 text-2sm font-medium text-muted-foreground"
		>
			<slot />
			<span
				v-if="props.count !== undefined"
				class="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded-full bg-accent px-1.5 text-xs font-medium text-foreground tabular-nums"
			>
				{{ props.count }}
			</span>
		</h3>
		<slot name="action" />
	</div>
</template>
