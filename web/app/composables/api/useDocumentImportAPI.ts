import type { DocumentImportResponse } from "~/utils"
import { redirectToLogin } from "~/plugins/03.api-fetch"
import { isRoleRefusal } from "~/utils/auth"
import { AUTH_SESSION_QUERY_KEYS } from "../useAuthSession"
import { DOCUMENT_QUERY_KEYS } from "./useDocumentAPI"

export interface DocumentImportFile {
	// the file's path inside the chosen folder, or its name
	path: string
	file: File
}

// a failed import request. statusCode is 0 when no response came back.
export class DocumentImportError extends Error {
	statusCode: number
	data: { code?: string } | null

	constructor(statusCode: number, data: { code?: string } | null) {
		super(`document import failed with status ${statusCode}`)
		this.statusCode = statusCode
		this.data = data
	}
}

export default function () {
	const { coreAPIBaseHttpURL } = useRuntimeConfig().public
	const nuxtApp = useNuxtApp()
	const route = useRoute()
	const queryCache = useQueryCache()

	// fetch reports no upload progress, so this request goes through
	// XMLHttpRequest instead of the api client. It sends the same
	// credentials, leaves the same way on a 401 and rereads the member
	// list on a role refusal.
	const importDocuments = useMutation({
		mutation: ({
			files,
			signal,
			onUploadProgress,
		}: {
			files: DocumentImportFile[]
			signal: AbortSignal
			// progress is a fraction from 0 to 1
			onUploadProgress: (progress: number) => void
		}) =>
			new Promise<DocumentImportResponse>((resolve, reject) => {
				// an abort before the start fires no event the listener below
				// could hear
				if (signal.aborted) {
					reject(new DOMException("the import was cancelled", "AbortError"))
					return
				}

				const body = new FormData()

				for (const { path, file } of files) {
					body.append("file", file, path)
				}

				const xhr = new XMLHttpRequest()
				xhr.open("POST", `${coreAPIBaseHttpURL}/api/documents/import`)
				xhr.withCredentials = true
				xhr.responseType = "json"

				xhr.upload.addEventListener("progress", (event) => {
					if (event.lengthComputable && event.total > 0) {
						onUploadProgress(event.loaded / event.total)
					}
				})

				// the last progress event may come before every byte is sent
				xhr.upload.addEventListener("load", () => {
					onUploadProgress(1)
				})

				xhr.addEventListener("load", () => {
					const data = xhr.response as unknown

					if (xhr.status >= 200 && xhr.status < 300) {
						resolve(data as DocumentImportResponse)
						return
					}

					if (xhr.status === 401) {
						void redirectToLogin(route.fullPath || "/", false, nuxtApp)
					}

					reject(
						new DocumentImportError(
							xhr.status,
							typeof data === "object" ? data : null,
						),
					)
				})

				xhr.addEventListener("error", () => {
					reject(new DocumentImportError(0, null))
				})

				xhr.addEventListener("abort", () => {
					reject(new DOMException("the import was cancelled", "AbortError"))
				})

				signal.addEventListener(
					"abort",
					() => {
						xhr.abort()
					},
					{ once: true },
				)

				xhr.send(body)
			}),
		onSuccess: async () => {
			await queryCache.invalidateQueries({ key: DOCUMENT_QUERY_KEYS.root })
		},
		// the role may have changed since the member list was read, so the
		// list is read again and the hidden actions follow it. The refusal
		// shows without waiting for that read, and a failed read keeps the
		// old list.
		onError: (err) => {
			if (isRoleRefusal(err)) {
				queryCache
					.invalidateQueries({ key: AUTH_SESSION_QUERY_KEYS.organization })
					.catch(() => undefined)
			}
		},
	})

	return { importDocuments }
}
