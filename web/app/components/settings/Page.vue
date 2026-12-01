<script lang="ts" setup>
const props = defineProps<{
	title: string
	description: string
}>()
const emit = defineEmits<{
	(e: "back"): void
}>()

const isDesktop = useMediaQuery("(min-width: 768px)")
</script>
<template>
	<div class="flex h-full min-h-0 flex-col">
		<div
			class="flex shrink-0 items-center gap-1 pt-4.5 pr-14 pb-2 pl-6 md:items-end md:justify-between md:gap-6 md:px-6 md:pt-7 md:pb-0 lg:px-10"
		>
			<ShadcnUiButton
				v-if="!isDesktop"
				type="button"
				variant="ghost-plain"
				class="-ml-1.5 p-0"
				@click="emit('back')"
			>
				<Icon name="mingcute:left-line" size="1.3rem" />
				<span class="sr-only">
					{{ $t("settings.back-button-screen-reader-hint") }}
				</span>
			</ShadcnUiButton>
			<div class="min-w-0 flex-1">
				<h2 class="truncate text-2xl font-semibold md:text-xl">
					{{ props.title }}
				</h2>
				<p v-if="isDesktop" class="mt-1 text-sm text-muted-foreground">
					{{ props.description }}
				</p>
			</div>
			<slot v-if="isDesktop" name="action" />
		</div>
		<div
			class="min-h-0 flex-1 overflow-y-auto px-6 pt-2 pb-6 md:pt-6 md:pb-8 lg:px-10"
		>
			<template v-if="!isDesktop">
				<p class="mb-4 text-sm text-muted-foreground">
					{{ props.description }}
				</p>
				<div v-if="$slots.action" class="-mt-1 mb-3 flex">
					<slot name="action" />
				</div>
			</template>
			<slot />
		</div>
	</div>
</template>
