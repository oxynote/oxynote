<script lang="ts" setup>
import { sidebarMenuButtonVariants } from "#layers/ui/app/components/shadcn/ui/sidebar"
import { cn } from "#layers/ui/app/lib/utils"
import type { SettingsNavGroup, SettingsPageID } from "./pages"

const props = defineProps<{
	groups: SettingsNavGroup[]
	activePage: SettingsPageID | null
}>()
const emit = defineEmits<{
	(e: "select", page: SettingsPageID): void
}>()

const config = useRuntimeConfig()
</script>
<template>
	<nav
		class="flex w-45 shrink-0 flex-col border-r bg-sidebar text-sidebar-foreground"
	>
		<ShadcnUiDialogTitle class="px-4 pt-5 pb-1 text-2base!">
			{{ $t("settings.title") }}
		</ShadcnUiDialogTitle>
		<ShadcnUiSidebarContent>
			<ShadcnUiSidebarGroup v-for="group in props.groups" :key="group.title">
				<ShadcnUiSidebarGroupLabel>
					{{ group.title }}
				</ShadcnUiSidebarGroupLabel>
				<ShadcnUiSidebarGroupContent>
					<ShadcnUiSidebarMenu class="gap-0">
						<ShadcnUiSidebarMenuItem v-for="page in group.pages" :key="page.id">
							<ShadcnUiSidebarMenuAction
								as="span"
								side="left"
								disable-direct-interaction
							>
								<Icon :name="page.icon" />
							</ShadcnUiSidebarMenuAction>
							<button
								type="button"
								data-size="md"
								:data-active="page.id === props.activePage"
								:aria-current="
									page.id === props.activePage ? 'page' : undefined
								"
								:class="
									cn(
										sidebarMenuButtonVariants({ size: 'md' }),
										'cursor-pointer',
									)
								"
								@click="emit('select', page.id)"
							>
								<span class="truncate">{{ page.title }}</span>
							</button>
						</ShadcnUiSidebarMenuItem>
					</ShadcnUiSidebarMenu>
				</ShadcnUiSidebarGroupContent>
			</ShadcnUiSidebarGroup>
		</ShadcnUiSidebarContent>
		<div
			v-if="config.public.appVersion"
			class="shrink-0 px-4 pt-2 pb-3 text-xs text-muted-foreground/70"
		>
			{{ $t("settings.version", { version: config.public.appVersion }) }}
		</div>
	</nav>
</template>
