import { documentTreePath } from "~/components/sidebar"

// the signed-in user's role on the open page, read from the page tree. Until
// the tree loads there is no role, which allows nothing.
export default function () {
	const editorStore = useEditorStore()
	const { fetchDocumentTree } = useDocumentAPI()

	const path = computed(() =>
		editorStore.activeDocumentId
			? documentTreePath(
					fetchDocumentTree.data.value ?? [],
					editorStore.activeDocumentId,
				)
			: [],
	)
	const canEditPage = computed(() =>
		documentRoleAllows(path.value.at(-1)?.role, "editor"),
	)
	const isTopLevelPage = computed(() => path.value.length <= 1)

	return {
		canEditPage,
		isTopLevelPage,
	}
}
