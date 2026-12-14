<script lang="ts" setup>
import type { ListedSubject } from "~/components/access/subject"

const props = defineProps<{
	subjects: ListedSubject[]
	// shown in place of the rows when there are none
	emptyText: string
	// the screen reader name of a row's remove button, given the row's name.
	// Without it the rows cannot be removed.
	removeHint?: (name: string) => string
}>()
const emit = defineEmits<{
	(e: "remove", subject: ListedSubject): void
}>()
</script>
<template>
	<SettingsCard>
		<div v-if="!props.subjects.length" class="text-2sm text-muted-foreground">
			{{ props.emptyText }}
		</div>
		<template
			v-for="(subject, index) in props.subjects"
			:key="`${subject.type}-${subject.id}`"
		>
			<div v-if="index > 0" class="my-3.5 h-px w-full bg-border" />
			<div class="flex items-center justify-between gap-4">
				<div class="flex min-w-0 items-center gap-2">
					<AccessSubjectAvatar :subject="subject" />
					<div class="flex min-w-0 flex-col">
						<div class="truncate text-sm">{{ subject.name }}</div>
						<div class="truncate text-2sm text-muted-foreground">
							{{ subject.description }}
						</div>
					</div>
				</div>
				<ShadcnUiButton
					v-if="props.removeHint"
					type="button"
					variant="ghost-plain"
					size="custom"
					class="shrink-0 p-0"
					@click="emit('remove', subject)"
				>
					<Icon name="mingcute:close-line" />
					<span class="sr-only">{{ props.removeHint(subject.name) }}</span>
				</ShadcnUiButton>
			</div>
		</template>
	</SettingsCard>
</template>
