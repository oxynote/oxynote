export default function () {
	// the reader's own read/edit choice. Whether the document's content can
	// actually be edited also depends on the branch, so content edits read
	// isEditable
	const editablePreference = usePersistentState<boolean>({
		key: "editor-editable",
		defaultValue: true,
	})

	// compact view caps and centers the editor column on wide screens. The
	// choice is kept while the screen is too narrow for it to matter, so it
	// comes back once the screen is wide again
	const compactViewPreference = usePersistentState<boolean>({
		key: "editor-compact-view",
		defaultValue: true,
	})

	const editorStore = useEditorStore()

	const isEditable = computed(
		() =>
			editablePreference.value &&
			!editorStore.activeBranchProtected &&
			!editorStore.activeBranchReadOnly,
	)

	function toggleIsEditable() {
		editablePreference.value = !editablePreference.value
	}

	function setEditable(v: boolean) {
		editablePreference.value = v
	}

	function toggleCompactView() {
		compactViewPreference.value = !compactViewPreference.value
	}

	function updateLock(v: boolean) {
		editorStore.updateLock(v)
	}

	return {
		prefersEditing: readonly(editablePreference),
		isEditable,
		// read only, or showing the diff, where two branches render at once
		// and neither can be edited
		isReadOnlyOrDiff: computed(
			() => !isEditable.value || editorStore.reviewableDiffActive,
		),
		toggleIsEditable,
		setEditable,
		isCompactView: computed(
			() => compactViewPreference.value && editorStore.compactViewAvailable,
		),
		toggleCompactView,
		isBranchProtected: computed(() => editorStore.activeBranchProtected),
		isLocked: computed(() => editorStore.locked), // locks are used by drag handle menus
		updateLock,
		isEditableAndUnlocked: computed(
			() => isEditable.value && !editorStore.locked,
		),
	}
}
