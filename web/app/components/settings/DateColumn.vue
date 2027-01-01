<script lang="ts" setup>
const props = defineProps<{
	label: string
	date?: Date | string | null
	fallback?: string
}>()
</script>
<template>
	<div class="flex w-24 shrink-0 flex-col text-2sm text-muted-foreground">
		<span>{{ props.label }}</span>
		<span v-if="props.date">{{ $d(new Date(props.date), "short") }}</span>
		<span v-else-if="props.fallback">{{ props.fallback }}</span>
	</div>
</template>
