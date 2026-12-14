<script setup lang="ts">
import IconStack, { type IconMetadata } from "./IconStack.vue"

const { useFetchDocumentMaintainersByDocId } = useDocumentAPI()
const { fetchOrganization } = useAuthSession()
const editorStore = useEditorStore()
const fetchMaintainers = useFetchDocumentMaintainersByDocId(
	() => editorStore.activeDocumentId,
)
const wsState = useWebSocketStateStore()
let unsubWsMaintainersChange: (() => void) | null | undefined = null

watchImmediate(
	() => editorStore.activeDocumentId,
	(newV) => {
		if (!newV) {
			return
		}

		if (unsubWsMaintainersChange) {
			unsubWsMaintainersChange()
			unsubWsMaintainersChange = null
		}

		unsubWsMaintainersChange = wsState.state?.subscribe(
			makeWsDocumentMaintainersChangeTopic(newV),
			() => {
				void fetchMaintainers.refetch()
			},
		)
	},
)

const maintainers = computed<IconMetadata[]>(() => {
	return (
		fetchOrganization.state.value.data?.data?.members
			// filter only members whose ID is in maintainerIDs
			.filter((m) => fetchMaintainers.state.value.data?.includes(m.userId))
			.map((m) => ({
				id: m.userId,
				name: m.user.name,
				url: m.user.image,
			})) ?? []
	)
})
// a maintainer who left the workspace is not among its members, so the
// document counts as having none
const hasNoMaintainer = computed(
	() =>
		!!fetchMaintainers.state.value.data &&
		!!fetchOrganization.state.value.data?.data &&
		!maintainers.value.length,
)
</script>

<template>
	<ShadcnUiPopover v-if="maintainers.length">
		<ShadcnUiPopoverTrigger as-child>
			<div class="flex">
				<IconStack
					:title="$t('editor.name-editor.maintainers')"
					clickable
					:icons="maintainers"
				/>
			</div>
		</ShadcnUiPopoverTrigger>
		<ShadcnUiPopoverContent
			v-if="maintainers.length"
			side="bottom"
			align="end"
			class="max-w-50 p-2"
		>
			<ul class="flex flex-col gap-1.5">
				<li
					v-for="maintainer in maintainers"
					:key="`${maintainer.id}`"
					class="flex items-center gap-1.5"
				>
					<ShadcnUiAvatar class="size-6 border">
						<ShadcnUiAvatarImage
							v-if="maintainer.url"
							:src="maintainer.url"
							:alt="$t('settings.profile.image-alt')"
						/>
						<ShadcnUiAvatarFallback v-else class="rounded-md text-2xs">
							<LazyDefaultAvatar kind="user" :seed="maintainer.id" decorative />
						</ShadcnUiAvatarFallback>
					</ShadcnUiAvatar>
					<span class="truncate text-2sm text-foreground">
						{{ maintainer.name }}
					</span>
				</li>
			</ul>
		</ShadcnUiPopoverContent>
	</ShadcnUiPopover>
	<div v-else-if="hasNoMaintainer" class="flex items-center gap-1">
		<span class="text-sm font-medium text-muted-foreground">
			{{ $t("editor.name-editor.maintainers") }}
		</span>
		<ShadcnUiTooltip>
			<ShadcnUiTooltipTrigger as-child>
				<span
					tabindex="0"
					class="flex size-6 items-center justify-center rounded-full border border-dashed border-muted-foreground/60 text-muted-foreground"
				>
					<Icon name="ph:question-mark-bold" class="size-3" />
					<span class="sr-only">
						{{ $t("editor.name-editor.no-maintainer") }}
					</span>
				</span>
			</ShadcnUiTooltipTrigger>
			<ShadcnUiTooltipContent class="px-2 py-1">
				{{ $t("editor.name-editor.no-maintainer") }}
			</ShadcnUiTooltipContent>
		</ShadcnUiTooltip>
	</div>
</template>
