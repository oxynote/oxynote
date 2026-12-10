import { toast } from "vue-sonner"
import ToastMessage from "./ToastMessage.vue"
import ToastProgress from "./ToastProgress.vue"
import { isRoleRefusal } from "~/utils/auth"

// a translated text whose params render in bold
export interface ToastText {
	keypath: string
	params: Record<string, string>
}

export function showToastMessage(
	type: "success" | "error" | "info" | "warning",
	title: string,
	description?: string | ToastText,
	action?: { label: string; onClick: () => void },
	// a persistent toast stays until the user closes it
	options?: { persistent?: boolean; id?: string },
) {
	const toastOptions = {
		...(action || options?.persistent
			? { duration: Number.POSITIVE_INFINITY }
			: {}),
		...(options?.id && { id: options.id }),
	}
	const toastId = toast.custom(
		() =>
			h(markRaw(ToastMessage), {
				type: type,
				title: title,
				description: description,
				action: action,
				onClose: () => {
					toast.dismiss(toastId)
				},
			}),
		Object.keys(toastOptions).length > 0 ? toastOptions : undefined,
	)
}

// the toast for a failed request. A role refusal already has the api
// client's own toast, so it gets no second one.
export function showRequestErrorToast(
	error: unknown,
	title: string,
	description?: string,
) {
	if (isRoleRefusal(error)) {
		return
	}

	showToastMessage("error", title, description)
}

export interface ProgressToast {
	// progress is a fraction from 0 to 1, or null while the total is unknown
	update(progress: number | null): void
	succeed(title: string): void
	fail(title: string): void
	dismiss(): void
}

// how long a settled progress toast stays, matching the toaster's default
const SETTLED_TOAST_DURATION_MS = 5000

// showProgressToast opens a toast that stays until the work it tracks
// settles, then shows the outcome in place and leaves on its own. The
// render function reads reactive state, so updates re-render the toast
// without pushing a new one.
export function showProgressToast(title: string): ProgressToast {
	const state = reactive<{
		status: "progress" | "success" | "error"
		title: string
		progress: number | null
	}>({
		status: "progress",
		title: title,
		progress: 0,
	})

	const toastId = toast.custom(
		() =>
			h(markRaw(ToastProgress), {
				status: state.status,
				title: state.title,
				progress: state.progress,
				onClose: dismiss,
			}),
		{ duration: Number.POSITIVE_INFINITY },
	)

	function dismiss() {
		toast.dismiss(toastId)
	}

	function settle(status: "success" | "error", settledTitle: string) {
		state.status = status
		state.title = settledTitle
		setTimeout(dismiss, SETTLED_TOAST_DURATION_MS)
	}

	return {
		update: (progress) => {
			state.progress = progress
		},
		succeed: (settledTitle) => {
			settle("success", settledTitle)
		},
		fail: (settledTitle) => {
			settle("error", settledTitle)
		},
		dismiss: dismiss,
	}
}
