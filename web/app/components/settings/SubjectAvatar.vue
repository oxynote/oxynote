<script lang="ts" setup>
import type { HTMLAttributes } from "vue"
import { cn } from "#layers/ui/app/lib/utils"
import type { SettingsSubject } from "./subject"

const props = defineProps<{
	subject: Pick<SettingsSubject, "type" | "id" | "name" | "image">
	class?: HTMLAttributes["class"]
}>()
</script>
<template>
	<!-- a team's picture is square and a person's is round -->
	<ShadcnUiAvatar
		:class="
			cn(
				'size-7 shrink-0 border',
				props.subject.type === 'group' && 'rounded-lg',
				props.class,
			)
		"
	>
		<ShadcnUiAvatarImage
			v-if="props.subject.image"
			:src="props.subject.image"
			:alt="
				props.subject.type === 'group'
					? $t('settings.teams.picture-alt')
					: $t('settings.profile.image-alt')
			"
		/>
		<ShadcnUiAvatarFallback
			:class="props.subject.type === 'group' && 'rounded-lg'"
		>
			<LazyDefaultAvatar
				:kind="props.subject.type === 'group' ? 'team' : 'user'"
				:seed="props.subject.id"
				decorative
			/>
		</ShadcnUiAvatarFallback>
	</ShadcnUiAvatar>
</template>
