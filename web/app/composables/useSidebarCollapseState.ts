// which sidebar rows are open, by id. An open row maps to 1.
export default function () {
	return usePersistentState<Record<string, number>>({
		key: "sidebar-item-collapse",
		defaultValue: () => {
			return {}
		},
		serializer: {
			write: (data) => btoa(jsonStableStringify(data)),
			read: (data) => JSON.parse(atob(data)) as Record<string, number>,
		},
	})
}
