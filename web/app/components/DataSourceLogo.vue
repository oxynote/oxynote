<script lang="ts" setup>
const props = defineProps<{
	type: DataSourceType
}>()

// each logo sits inside the circle with room around it, so a square logo
// is never cut off. The two Victoria products share one mark, so they
// share one icon and differ only in colour.
const icon = computed((): { name: string; class?: string } => {
	switch (props.type) {
		case DataSourceType.VictoriaMetrics:
			return {
				name: "simple-icons:victoriametrics",
				class: "text-data-source-victoriametrics",
			}
		case DataSourceType.Loki:
			return { name: "custom-icons:loki" }
		case DataSourceType.VictoriaLogs:
			return {
				name: "simple-icons:victoriametrics",
				class: "text-data-source-victorialogs",
			}
		case DataSourceType.OpenSearch:
			return { name: "custom-icons:opensearch" }
		case DataSourceType.Elasticsearch:
			return { name: "custom-icons:elasticsearch" }
		case DataSourceType.PostgreSQL:
			return { name: "devicon:postgresql" }
		case DataSourceType.Supabase:
			return { name: "devicon:supabase" }
		case DataSourceType.MySQL:
			return { name: "devicon:mysql" }
		case DataSourceType.MariaDB:
			return { name: "devicon:mariadb" }
		default:
			// a newer server may send a type this build does not know
			return { name: "devicon:prometheus" }
	}
})
</script>
<template>
	<div
		class="flex shrink-0 items-center justify-center rounded-full bg-background"
	>
		<Icon :name="icon.name" :class="['size-2/3', icon.class]" />
	</div>
</template>
