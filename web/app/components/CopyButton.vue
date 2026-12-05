<script lang="ts" setup>
// how long the button shows that it copied
const COPIED_MS = 700

const props = defineProps<{
	text: string
	label: string
	copiedLabel: string
	iconClass?: string
}>()

const copied = refAutoReset(false, COPIED_MS)

async function copy() {
	try {
		await navigator.clipboard.writeText(props.text)
	} catch {
		// the browser refused the clipboard, so there is no copy to show
		return
	}

	copied.value = true
}
</script>
<template>
	<ShadcnUiButton type="button" variant="ghost-plain" @click="copy">
		<Icon
			:name="copied ? 'mingcute:check-line' : 'mingcute:copy-2-line'"
			:class="props.iconClass"
		/>
		<span class="sr-only">
			{{ copied ? props.copiedLabel : props.label }}
		</span>
	</ShadcnUiButton>
</template>
