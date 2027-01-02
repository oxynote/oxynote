import type { DocumentImportFile } from "~/composables/api/useDocumentImportAPI"
import type {
	DocumentImportLossKind,
	DocumentImportResponse,
	DocumentImportSkipReason,
} from "~/utils"

// the most bytes the server takes in one import (100 MB)
export const MAX_IMPORT_BYTES = 100_000_000

// sizes from here on show in MB, because they would round to "1000 KB"
const MB_FROM_BYTES = 999_950

// the files the server turns into pages, and the images it shows
const PAGE_EXTENSIONS = new Set([".md", ".markdown", ".mdx", ".txt"])
const IMAGE_EXTENSIONS = new Set([
	".avif",
	".bmp",
	".gif",
	".jpeg",
	".jpg",
	".png",
	".svg",
	".webp",
])

export interface ImportSelection {
	kind: "folder" | "zip" | "file" | "files"
	name: string
	files: DocumentImportFile[]
	bytes: number
	pages: number
	images: number
	others: number
}

export type ImportReportRow =
	| { path: string; line?: number; loss: DocumentImportLossKind }
	| { more: number; loss: DocumentImportLossKind }
	| { path: string; skipped: DocumentImportSkipReason }

// selectionFromFiles reads what a file picker returned. A folder picker
// names each file by its path inside the folder.
export function selectionFromFiles(
	files: File[],
	folder: boolean,
): ImportSelection | null {
	const entries = files.map((file) => ({
		path: (folder && file.webkitRelativePath) || file.name,
		file: file,
	}))

	return folder ? folderSelection(entries) : looseSelection(entries)
}

// selectionFromDrop reads what was dropped: one folder, or any number of
// files. A dropped folder is walked for its files. The entries are taken
// before the first await, because a drop's items are only readable while
// its event is handled.
export async function selectionFromDrop(
	transfer: DataTransfer,
): Promise<ImportSelection | null> {
	const entries = Array.from(transfer.items)
		.filter((item) => item.kind === "file")
		.map((item) => item.webkitGetAsEntry())
		.filter((entry) => entry !== null)

	if (!entries.length) {
		return selectionFromFiles(Array.from(transfer.files), false)
	}

	const files = (await Promise.all(entries.map(readEntry))).flat()

	return entries.length === 1 && entries[0]?.isDirectory
		? folderSelection(files)
		: looseSelection(files)
}

// importError says why a selection cannot be imported, or null. A zip
// is opened only by the server, so only its size is checked here.
export function importError(
	selection: ImportSelection,
): "too-large" | "no-markdown" | null {
	if (selection.bytes > MAX_IMPORT_BYTES) {
		return "too-large"
	}

	if (selection.kind !== "zip" && selection.pages === 0) {
		return "no-markdown"
	}

	return null
}

// formatImportSize writes bytes in the decimal units the size limit uses,
// with one decimal that is dropped when it is zero: "12.4 MB", "100 MB"
export function formatImportSize(bytes: number): string {
	if (bytes < 1000) {
		return `${bytes} B`
	}

	const unit = bytes < MB_FROM_BYTES ? "KB" : "MB"

	return `${formatImportAmount(bytes, bytes)} ${unit}`
}

// formatImportAmount writes the part of total that is done in total's
// unit, without the unit: "7.8" of "12.4 MB"
export function formatImportAmount(bytes: number, total: number): string {
	if (total < 1000) {
		return String(Math.round(bytes))
	}

	const divisor = total < MB_FROM_BYTES ? 1000 : 1_000_000

	return (bytes / divisor).toFixed(1).replace(/\.0$/, "")
}

// importReportRows lists an import's losses and skipped files, one row
// per place. The server lists at most 20 places for each kind of loss, so
// a kind with more ends with a row that counts the places left out.
export function importReportRows(
	response: DocumentImportResponse,
): ImportReportRow[] {
	return [
		...response.losses.flatMap((group): ImportReportRow[] => {
			const rows: ImportReportRow[] = group.places.map((place) => ({
				path: place.path,
				line: place.line,
				loss: group.kind,
			}))
			const more = group.count - group.places.length

			return more > 0 ? [...rows, { more: more, loss: group.kind }] : rows
		}),
		...response.skipped.map((item) => ({
			path: item.path,
			skipped: item.reason,
		})),
	]
}

// importReportCount counts an import's losses and skipped files, also the
// losses whose places the report does not list
export function importReportCount(response: DocumentImportResponse): number {
	return (
		response.losses.reduce((sum, group) => sum + group.count, 0) +
		response.skipped.length
	)
}

function folderSelection(files: DocumentImportFile[]): ImportSelection | null {
	const [first] = files
	if (!first) {
		return null
	}

	return {
		...summarize(files),
		kind: "folder",
		name: first.path.split("/")[0] ?? first.path,
	}
}

function looseSelection(files: DocumentImportFile[]): ImportSelection | null {
	const [first] = files
	if (!first) {
		return null
	}

	const ext = extension(first.path)
	let kind: ImportSelection["kind"] = "files"

	// a single file that is no page reads as "1 file", not as Markdown
	if (files.length === 1 && ext === ".zip") {
		kind = "zip"
	} else if (files.length === 1 && PAGE_EXTENSIONS.has(ext)) {
		kind = "file"
	}

	return {
		...summarize(files),
		kind: kind,
		name: first.file.name,
	}
}

function summarize(files: DocumentImportFile[]) {
	let bytes = 0
	let pages = 0
	let images = 0

	for (const { path, file } of files) {
		bytes += file.size
		const ext = extension(path)

		if (PAGE_EXTENSIONS.has(ext)) {
			pages++
		} else if (IMAGE_EXTENSIONS.has(ext)) {
			images++
		}
	}

	return {
		files: files,
		bytes: bytes,
		pages: pages,
		images: images,
		others: files.length - pages - images,
	}
}

function extension(path: string): string {
	const name = path.slice(path.lastIndexOf("/") + 1)
	const dot = name.lastIndexOf(".")

	return dot > 0 ? name.slice(dot).toLowerCase() : ""
}

async function readEntry(
	entry: FileSystemEntry,
): Promise<DocumentImportFile[]> {
	if (isFileEntry(entry)) {
		const file = await new Promise<File>((resolve, reject) => {
			entry.file(resolve, reject)
		})

		// fullPath starts at the drop's root with a slash
		return [{ path: entry.fullPath.replace(/^\//, ""), file: file }]
	}

	if (!isDirectoryEntry(entry)) {
		return []
	}

	const reader = entry.createReader()
	const children: FileSystemEntry[] = []

	// a reader hands out its entries in batches, until an empty one
	for (;;) {
		const batch = await new Promise<FileSystemEntry[]>((resolve, reject) => {
			reader.readEntries(resolve, reject)
		})
		if (!batch.length) {
			break
		}

		children.push(...batch)
	}

	return (await Promise.all(children.map(readEntry))).flat()
}

function isFileEntry(entry: FileSystemEntry): entry is FileSystemFileEntry {
	return entry.isFile
}

function isDirectoryEntry(
	entry: FileSystemEntry,
): entry is FileSystemDirectoryEntry {
	return entry.isDirectory
}
