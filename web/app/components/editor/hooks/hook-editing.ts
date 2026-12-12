export function useHookEditing() {
	const editorStore = useEditorStore()
	const { prefersEditing, isBranchProtected } = useEditorMeta()
	const { canManageHooks } = useActiveDocumentRole()

	const canEditHooks = computed(
		() =>
			canManageHooks.value && prefersEditing.value && !isBranchProtected.value,
	)
	const isHookReadOnlyOrDiff = computed(
		() => !canEditHooks.value || editorStore.reviewableDiffActive,
	)

	return { canManageHooks, canEditHooks, isHookReadOnlyOrDiff }
}
