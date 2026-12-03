<script lang="ts" setup>
const props = defineProps<{
	feeds: ("metrics" | "logs")[]
}>()
</script>
<template>
	<span
		v-for="feed in props.feeds"
		:key="feed"
		class="shrink-0 rounded-full border bg-background px-1.75 py-px text-xs leading-4 font-medium"
	>
		{{ $t(`settings.data-sources.filters.${feed}`) }}
	</span>
</template>
