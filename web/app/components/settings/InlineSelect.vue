<script lang="ts" setup generic="T extends string">
const props = defineProps<{
	// shown on the button. The value can have no option of its own.
	label: string
	modelValue: string
	options: {
		value: T
		label: string
		description?: string
		disabled?: boolean
	}[]
	align?: "center" | "end"
	// the id of the text that names the select
	labelledby?: string
}>()
const emit = defineEmits<{
	(event: "update:modelValue", value: T): void
}>()

const id = useId()
</script>
<template>
	<ShadcnUiSelect
		:model-value="props.modelValue"
		@update:model-value="(value) => emit('update:modelValue', value as T)"
	>
		<ShadcnUiSelectTrigger disable-default-styles as-child>
			<ShadcnUiButton
				:id="id"
				type="button"
				variant="ghost-plain"
				size="custom"
				class="gap-0.5 text-2sm text-foreground"
				:aria-labelledby="
					props.labelledby ? `${props.labelledby} ${id}` : undefined
				"
			>
				{{ props.label }}
				<Icon
					name="lucide:chevron-down"
					class="size-3.5 translate-y-0.25 text-muted-foreground"
				/>
			</ShadcnUiButton>
		</ShadcnUiSelectTrigger>
		<ShadcnUiSelectContent inside-modal :align="props.align" class="max-w-72">
			<ShadcnUiSelectItem
				v-for="option in props.options"
				:key="option.value"
				:value="option.value"
				:disabled="option.disabled"
			>
				<div class="flex min-w-0 flex-col gap-0.5 whitespace-normal">
					<span class="text-2sm text-popover-foreground">
						{{ option.label }}
					</span>
					<span v-if="option.description" class="text-xs text-muted-foreground">
						{{ option.description }}
					</span>
				</div>
			</ShadcnUiSelectItem>
		</ShadcnUiSelectContent>
	</ShadcnUiSelect>
</template>
