<script setup lang="ts">
import { EditorContent, type Editor } from "@tiptap/vue-3"
import Bold from "@tiptap/extension-bold"
import Code from "@tiptap/extension-code"
import Italic from "@tiptap/extension-italic"
import Strike from "@tiptap/extension-strike"
import Blockquote from "@tiptap/extension-blockquote"
import Underline from "@tiptap/extension-underline"
import { CODE_BLOCK_NAME } from "../blocks/node-names"

const props = defineProps<{
	editor: Editor | undefined
}>()
</script>
<template>
	<div
		class="@container flex min-w-0 flex-1 flex-col rounded-md border border-input"
	>
		<EditorContent :editor="props.editor" />
		<div class="flex items-center justify-between gap-2 p-0.75">
			<div class="flex items-center gap-0.75">
				<ShadcnUiButton
					size="icon-sm"
					variant="ghost"
					:active="props.editor?.isActive(Bold.name)"
					@click="props.editor?.chain().focus().toggleBold().run()"
				>
					<Icon name="lucide:bold" />
				</ShadcnUiButton>
				<ShadcnUiButton
					size="icon-sm"
					variant="ghost"
					:active="props.editor?.isActive(Italic.name)"
					@click="props.editor?.chain().focus().toggleItalic().run()"
				>
					<Icon name="lucide:italic" />
				</ShadcnUiButton>
				<ShadcnUiButton
					size="icon-sm"
					variant="ghost"
					:active="props.editor?.isActive(Underline.name)"
					@click="props.editor?.chain().focus().toggleUnderline().run()"
				>
					<Icon name="lucide:underline" />
				</ShadcnUiButton>
				<ShadcnUiButton
					size="icon-sm"
					variant="ghost"
					:active="props.editor?.isActive(Strike.name)"
					@click="props.editor?.chain().focus().toggleStrike().run()"
				>
					<Icon name="lucide:strikethrough" />
				</ShadcnUiButton>
				<ShadcnUiButton
					size="icon-sm"
					variant="ghost"
					:active="props.editor?.isActive(Blockquote.name)"
					@click="props.editor?.chain().focus().toggleBlockquote().run()"
				>
					<Icon name="lucide:quote" />
				</ShadcnUiButton>
				<ShadcnUiButton
					size="icon-sm"
					variant="ghost"
					:active="props.editor?.isActive(Code.name)"
					@click="props.editor?.chain().focus().toggleCode().run()"
				>
					<Icon name="lucide:code" />
				</ShadcnUiButton>
				<ShadcnUiButton
					size="icon-sm"
					variant="ghost"
					:active="props.editor?.isActive(CODE_BLOCK_NAME)"
					@click="
						() => {
							if (!props.editor) {
								return
							}

							const { from, to } = props.editor.state.selection
							const selectedText = props.editor.state.doc.textBetween(
								from,
								to,
								'\n',
							)

							props.editor
								.chain()
								.focus()
								.insertContent({
									type: CODE_BLOCK_NAME,
									content: selectedText
										? [{ type: 'text', text: selectedText }]
										: [],
								})
								.run()
						}
					"
				>
					<Icon :name="BLOCK_ICONS.codeBlock" />
				</ShadcnUiButton>
			</div>
			<div class="flex items-center gap-1">
				<slot />
			</div>
		</div>
	</div>
</template>
