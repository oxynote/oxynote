<script setup lang="ts">
import { EditorContent, useEditor } from "@tiptap/vue-3"
import { CommentClass, CommentExtensions } from "./utils"
import { cn } from "#layers/ui/app/lib/utils"

const props = defineProps<{
	content: Record<string, any>
}>()

// destroying the editor empties its text, but a closing thread still fades
// out. So a comment in view swaps its text for a copy first. This hook is
// set before useEditor, so it runs before useEditor destroys the editor.
onBeforeUnmount(() => {
	const dom = editor.value?.view.dom
	if (!dom) {
		return
	}

	const { top, bottom } = dom.getBoundingClientRect()
	if (bottom > 0 && top < window.innerHeight) {
		dom.replaceWith(dom.cloneNode(true))
	}
})

const editor = useEditor({
	editorProps: {
		attributes: {
			class: cn(CommentClass),
			spellcheck: "false",
		},
	},
	content: props.content,
	extensions: CommentExtensions,
	editable: false,
})

// Update editor content when prop changes (needed for virtual scroller item recycling)
watchDeep(
	() => props.content,
	(newContent) => {
		// eslint-disable-next-line @typescript-eslint/no-unnecessary-condition -- content originates from an untyped api payload and may be nullish at runtime despite the prop type
		if (editor.value && newContent) {
			editor.value.commands.setContent(newContent)
		}
	},
)
</script>

<template>
	<EditorContent v-if="editor" :editor="editor" />
</template>
