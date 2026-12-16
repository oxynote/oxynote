<script lang="ts" setup>
import CodeMirror from "vue-codemirror6"
import { githubLight, githubDark } from "@uiw/codemirror-theme-github"
import { EditorState } from "@codemirror/state"
import { bracketMatching, indentUnit } from "@codemirror/language"
import {
	closeBrackets,
	autocompletion,
	closeCompletion,
	startCompletion,
} from "@codemirror/autocomplete"
import { type EditorView, keymap, tooltips } from "@codemirror/view"
import { minimalSetup } from "codemirror"
import { cn } from "#layers/ui/app/lib/utils"
import {
	codemirrorTheme,
	trimEditorWhitespace,
	useQueryEditorExtension,
} from "./codemirror"
import type { TimeRangePreset } from "~/utils/time-range"
import { indentWithTab } from "@codemirror/commands"
import { DiffStatus } from "~/components/editor/diff/position-map"

let wasFocusedAtLeastOnce = false

const props = defineProps<{
	diffStatus?: DiffStatus | null
	dataSourceId: string | null | undefined // null disables the editor (it affects the autocompletions)
	timeRange: TimeRangePreset | null | undefined
}>()
const emit = defineEmits<{
	(event: "focus-change", focused: boolean): void
}>()

const query = defineModel<string>({ default: "" })
const queryEditorElem = useTemplateRef("query-editor")
const { isDark } = useAppearance()
const { isEditable } = useEditorMeta()
const editorStore = useEditorStore()
const { t } = useI18n({ useScope: "global" })
const { fetchVariables } = useVariableAPI()

const variables = computed(() => fetchVariables.data.value ?? [])
const isEditingDisabled = computed(
	() => !isEditable.value || editorStore.reviewableDiffActive,
)
const queryExtension = useQueryEditorExtension(
	t,
	() => props.dataSourceId,
	() => props.timeRange,
	() => !isEditingDisabled.value,
	variables,
)

const languages = computed(() => queryExtension.languages.value)
const showsLanguages = computed(
	() => !!languages.value && !isEditingDisabled.value,
)
const language = ref<string>()

const extensions = computed(() => {
	const res = [
		codemirrorTheme,
		minimalSetup,
		bracketMatching(),
		closeBrackets(),
		tooltips({ parent: document.body }),
		autocompletion({
			closeOnBlur: false,
		}),
		indentUnit.of("\t"),
		EditorState.tabSize.of(8),
		keymap.of([
			indentWithTab,
			{
				key: normalizeShortcut(
					SHORTCUT_ACTIONS.openEditorCompletionMenu.keyboardKey,
					HostOsType.Other,
					"codemirror",
				),
				mac: normalizeShortcut(
					SHORTCUT_ACTIONS.openEditorCompletionMenu.keyboardKey,
					HostOsType.MacOS,
					"codemirror",
				),
				run: startCompletion,
				preventDefault: true,
			},
		]),
	]
	if (queryExtension.extensions.value) {
		res.push(...queryExtension.extensions.value)
	}

	return res
})

watchImmediate(
	languages,
	(options) => {
		if (
			options &&
			(!language.value || !Object.hasOwn(options, language.value))
		) {
			language.value = Object.keys(options)[0]
		}
	},
)

function handleFocusChange(focused: boolean) {
	if (focused) {
		wasFocusedAtLeastOnce = true
		emit("focus-change", true)
	} else if (wasFocusedAtLeastOnce) {
		try {
			const view = queryEditorElem.value?.view as EditorView | undefined
			if (view) {
				closeCompletion(view) // close autocomplete tooltip
				trimEditorWhitespace(view)

				// clear selection by collapsing to cursor position
				view.dispatch({
					selection: { anchor: view.state.selection.main.head },
				})
			}
		} catch {
			// Ignore errors when accessing the view during blur
			// This can happen when the editor is unmounting or in a
			// transitional state
		}

		emit("focus-change", false)
	}
}
</script>
<template>
	<div class="relative">
		<CodeMirror
			ref="query-editor"
			v-model="query"
			:class="
				cn(
					'query-editor pointer-events-auto rounded-md border border-border opacity-100 transition-opacity duration-150',
					(!props.dataSourceId || !props.timeRange) && 'opacity-50',
					isEditingDisabled && 'query-editor--readonly',
					props.diffStatus === DiffStatus.Added && 'bg-diff-field-added',
					props.diffStatus === DiffStatus.Removed && 'bg-diff-field-removed',
					showsLanguages && '[&_.cm-content]:pr-20',
				)
			"
			wrap
			:readonly="isEditingDisabled"
			:disabled="!props.dataSourceId || !props.timeRange"
			:placeholder="queryExtension.placeholder.value"
			:extensions="[isDark ? githubDark : githubLight, ...extensions]"
			@focus="handleFocusChange"
		/>
		<!--
			the box is as tall as a one-line field, so the selector is centred
			on the first line. It sits above the editor, which has z-index 100.
		-->
		<div
			v-if="showsLanguages && languages"
			class="absolute top-0 right-2 z-101 flex h-[1.7625rem] items-center"
		>
			<ShadcnUiSelect v-model="language">
				<ShadcnUiSelectTrigger
					ghost
					size="custom"
					class="gap-0.5 text-xs text-muted-foreground transition-opacity duration-150 active:opacity-90 [&_svg]:mt-0.5 [&_svg]:size-3"
				>
					<ShadcnUiSelectValue />
				</ShadcnUiSelectTrigger>
				<ShadcnUiSelectContent side="bottom" align="end" inside-modal>
					<ShadcnUiSelectItem
						v-for="[key, name] in Object.entries(languages)"
						:key="key"
						:value="key"
						class="text-xs"
					>
						{{ name }}
					</ShadcnUiSelectItem>
				</ShadcnUiSelectContent>
			</ShadcnUiSelect>
		</div>
	</div>
</template>

<style>
.query-editor--readonly .cm-cursor {
	border-left-color: transparent !important;
}
</style>
