import { documentTreePath } from "~/components/sidebar"

// what the signed-in user may do on the open document, from their role on it.
// The role is read from the document tree. Until the tree loads there is no
// role, which allows nothing.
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
	const permissions = computed(() =>
		documentPermissions(path.value.at(-1)?.role),
	)
	const isTopLevelDocument = computed(() => path.value.length <= 1)

	function permission(name: keyof DocumentPermissions) {
		return computed(() => permissions.value[name])
	}

	return {
		canComment: permission("canComment"),
		canManageHooks: permission("canManageHooks"),
		canTagBranch: permission("canTagBranch"),
		canRequestReview: permission("canRequestReview"),
		canManageBranches: permission("canManageBranches"),
		canDeleteDocument: permission("canDeleteDocument"),
		isTopLevelDocument,
	}
}
