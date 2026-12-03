<script lang="ts" setup>
import type { SettingsNavGroup, SettingsPageID } from "./pages"

const props = defineProps<{
	groups: SettingsNavGroup[]
}>()
const emit = defineEmits<{
	(e: "select", page: SettingsPageID): void
}>()

const config = useRuntimeConfig()
</script>
<template>
	<div class="flex h-full flex-col">
		<ShadcnUiDialogTitle class="shrink-0 px-6 pt-6 pb-2 text-2xl">
			{{ $t("settings.title") }}
		</ShadcnUiDialogTitle>
		<nav class="min-h-0 flex-1 overflow-y-auto px-6 pt-3 pb-6">
			<template v-for="(group, index) in props.groups" :key="group.title">
				<SettingsSectionLabel :class="index > 0 && 'mt-6'">
					{{ group.title }}
				</SettingsSectionLabel>
				<div
					class="flex flex-col divide-y overflow-hidden rounded-md border bg-muted/50"
				>
					<button
						v-for="page in group.pages"
						:key="page.id"
						type="button"
						class="flex h-9 cursor-pointer items-center gap-1.5 px-3 text-left text-2sm text-sidebar-foreground hover:bg-sidebar-accent/50 active:bg-sidebar-accent"
						@click="emit('select', page.id)"
					>
						<Icon
							:name="page.icon"
							:class="[
								'size-4 shrink-0 text-sidebar-foreground/80',
								page.iconClass,
							]"
						/>
						<span class="min-w-0 flex-1 truncate">{{ page.title }}</span>
						<Icon
							name="mingcute:right-line"
							class="size-4 shrink-0 text-sidebar-foreground/70"
						/>
					</button>
				</div>
			</template>
			<div
				v-if="config.public.appVersion"
				class="mt-6 text-xs text-muted-foreground/70"
			>
				{{ $t("settings.version", { version: config.public.appVersion }) }}
			</div>
		</nav>
	</div>
</template>
