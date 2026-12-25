import { describe, expect as staticExpect, it, vi } from "vitest"
import {
	MAX_IMPORT_BYTES,
	formatImportAmount,
	formatImportSize,
	importError,
	importReportCount,
	importReportRows,
	selectionFromDrop,
	selectionFromFiles,
	type ImportSelection,
} from "./document-import"

// asymmetric matchers are typed any, which the type-aware lint rejects
const ANY_FILE = staticExpect.any(File) as unknown as File

const REPORT = {
	documentId: "d1",
	pages: 3,
	losses: [
		{
			kind: "component" as const,
			count: 5,
			places: [{ path: "guides/setup.md", line: 4 }, { path: "api/ref.mdx" }],
		},
	],
	skipped: [{ path: "assets/intro.mov", reason: "unreferenced" as const }],
}

describe("document-import", () => {
	describe("selectionFromFiles", () => {
		it("names a picked folder after its top folder and keeps each path", ({
			expect,
		}) => {
			const selection = selectionFromFiles(
				[
					folderFile("handbook/README.md", 10),
					folderFile("handbook/guide/setup.md", 20),
					folderFile("handbook/img/logo.png", 30),
					folderFile("handbook/notes.pdf", 40),
				],
				true,
			)

			expect(selection).toEqual({
				kind: "folder",
				name: "handbook",
				files: [
					{ path: "handbook/README.md", file: ANY_FILE },
					{ path: "handbook/guide/setup.md", file: ANY_FILE },
					{ path: "handbook/img/logo.png", file: ANY_FILE },
					{ path: "handbook/notes.pdf", file: ANY_FILE },
				],
				bytes: 100,
				pages: 2,
				images: 1,
				others: 1,
			})
		})

		it.for([
			{ name: "one Markdown file", input: ["a.md"], expected: "file" },
			{ name: "one image", input: ["logo.png"], expected: "files" },
			{ name: "one zip", input: ["export.ZIP"], expected: "zip" },
			{ name: "several files", input: ["a.md", "b.zip"], expected: "files" },
		])(
			"reads $name as a $expected selection",
			({ input, expected }, { expect }) => {
				const selection = selectionFromFiles(
					input.map((name) => new File(["x"], name)),
					false,
				)

				expect.soft(selection?.kind).toBe(expected)
				expect.soft(selection?.name).toBe(input[0])
			},
		)

		it("counts every page extension, in any case, as Markdown", ({
			expect,
		}) => {
			const selection = selectionFromFiles(
				["a.md", "b.MARKDOWN", "c.mdx", "d.txt", "e", ".md"].map(
					(name) => new File(["x"], name),
				),
				false,
			)

			expect.soft(selection?.pages).toBe(4)
			expect.soft(selection?.others).toBe(2)
		})

		it("returns null when nothing was picked", ({ expect }) => {
			expect.soft(selectionFromFiles([], false)).toBeNull()
			expect.soft(selectionFromFiles([], true)).toBeNull()
		})
	})

	describe("selectionFromDrop", () => {
		it("walks a dropped folder through every batch of its reader", async ({
			expect,
		}) => {
			const folder = directoryEntry("/handbook", [
				[fileEntry("/handbook/README.md", 5)],
				[
					directoryEntry("/handbook/guide", [
						[fileEntry("/handbook/guide/setup.md", 7)],
					]),
				],
			])

			const selection = await selectionFromDrop(transferOf([folder]))

			expect(selection).toMatchObject({
				kind: "folder",
				name: "handbook",
				bytes: 12,
				pages: 2,
			})
			expect(selection?.files.map((f) => f.path)).toEqual([
				"handbook/README.md",
				"handbook/guide/setup.md",
			])
		})

		it("reads several dropped items as loose files", async ({ expect }) => {
			const selection = await selectionFromDrop(
				transferOf([fileEntry("/a.md", 1), fileEntry("/b.png", 2)]),
			)

			expect(selection).toMatchObject({ kind: "files", name: "a.md", pages: 1 })
		})

		it("reads the transfer's files when its items carry no entries", async ({
			expect,
		}) => {
			const transfer = {
				items: [{ kind: "file", webkitGetAsEntry: () => null }],
				files: [new File(["x"], "export.zip")],
			} as unknown as DataTransfer

			const selection = await selectionFromDrop(transfer)

			expect(selection).toMatchObject({ kind: "zip", name: "export.zip" })
		})

		it("ignores dropped items that are not files", async ({ expect }) => {
			const webkitGetAsEntry = vi.fn(() => null)
			const transfer = {
				items: [{ kind: "string", webkitGetAsEntry }],
				files: [],
			} as unknown as DataTransfer

			const selection = await selectionFromDrop(transfer)

			expect.soft(selection).toBeNull()
			expect.soft(webkitGetAsEntry).toHaveBeenCalledTimes(0)
		})

		it("skips an entry that is neither a file nor a folder", async ({
			expect,
		}) => {
			const other = { isFile: false, isDirectory: false, fullPath: "/x" }

			const selection = await selectionFromDrop(
				transferOf([fileEntry("/a.md", 1), other as FileSystemEntry]),
			)

			expect(selection?.files.map((f) => f.path)).toEqual(["a.md"])
		})

		it("rejects when a dropped file cannot be read", async ({ expect }) => {
			const broken = {
				isFile: true,
				isDirectory: false,
				fullPath: "/a.md",
				file: (_: unknown, reject: (err: Error) => void) => {
					reject(new Error("gone"))
				},
			}

			await expect(
				selectionFromDrop(transferOf([broken as unknown as FileSystemEntry])),
			).rejects.toThrow("gone")
		})
	})

	describe("importError", () => {
		it.for([
			{
				name: "a folder within the limit",
				input: { kind: "folder", bytes: MAX_IMPORT_BYTES, pages: 1 },
				expected: null,
			},
			{
				name: "a folder over the limit",
				input: { kind: "folder", bytes: MAX_IMPORT_BYTES + 1, pages: 1 },
				expected: "too-large",
			},
			{
				name: "files without Markdown",
				input: { kind: "files", bytes: 1, pages: 0 },
				expected: "no-markdown",
			},
			{
				name: "a zip, whose pages are unknown",
				input: { kind: "zip", bytes: 1, pages: 0 },
				expected: null,
			},
		] as const)(
			"finds $expected for $name",
			({ input, expected }, { expect }) => {
				expect(importError(input as unknown as ImportSelection)).toBe(expected)
			},
		)
	})

	describe("formatImportSize", () => {
		it.for([
			{ input: 999, expected: "999 B" },
			{ input: 1500, expected: "1.5 KB" },
			{ input: 999_960, expected: "1 MB" },
			{ input: 12_400_000, expected: "12.4 MB" },
			{ input: MAX_IMPORT_BYTES, expected: "100 MB" },
		])(
			"writes $input bytes as $expected",
			({ input, expected }, { expect }) => {
				expect(formatImportSize(input)).toBe(expected)
			},
		)
	})

	describe("formatImportAmount", () => {
		it.for([
			{ name: "bytes", input: [400.4, 900], expected: "400" },
			{ name: "kilobytes", input: [700, 1500], expected: "0.7" },
			{ name: "megabytes", input: [7_800_000, 12_400_000], expected: "7.8" },
			{
				name: "megabytes near 1 MB",
				input: [500_000, 999_960],
				expected: "0.5",
			},
		])(
			"writes the done part in the total's $name",
			({ input, expected }, { expect }) => {
				expect(formatImportAmount(input[0] ?? 0, input[1] ?? 0)).toBe(expected)
			},
		)
	})

	describe("importReportRows", () => {
		it.for([
			{
				name: "a loss has more places than it lists",
				input: REPORT,
				expected: [
					{ path: "guides/setup.md", line: 4, loss: "component" },
					{ path: "api/ref.mdx", line: undefined, loss: "component" },
					{ more: 3, loss: "component" },
					{ path: "assets/intro.mov", skipped: "unreferenced" },
				],
			},
			{
				name: "every place of a loss is listed",
				input: {
					...REPORT,
					losses: [
						{
							kind: "component" as const,
							count: 1,
							places: [{ path: "api/ref.mdx" }],
						},
					],
					skipped: [],
				},
				expected: [{ path: "api/ref.mdx", line: undefined, loss: "component" }],
			},
		])(
			"lists the rows of a report where $name",
			({ input, expected }, { expect }) => {
				expect(importReportRows(input)).toEqual(expected)
			},
		)
	})

	describe("importReportCount", () => {
		it("counts places the report does not list", ({ expect }) => {
			expect(importReportCount(REPORT)).toBe(6)
		})
	})
})

function folderFile(path: string, size: number): File {
	const file = new File(["x".repeat(size)], path.split("/").at(-1) ?? path)
	Object.defineProperty(file, "webkitRelativePath", { value: path })

	return file
}

function fileEntry(fullPath: string, size: number): FileSystemEntry {
	const file = new File(["x".repeat(size)], fullPath.split("/").at(-1) ?? "")

	return {
		isFile: true,
		isDirectory: false,
		fullPath: fullPath,
		file: (resolve: (file: File) => void) => {
			resolve(file)
		},
	} as unknown as FileSystemEntry
}

// a folder whose reader hands out batches, then an empty one
function directoryEntry(
	fullPath: string,
	batches: FileSystemEntry[][],
): FileSystemEntry {
	return {
		isFile: false,
		isDirectory: true,
		fullPath: fullPath,
		createReader: () => {
			const queue = [...batches, []]

			return {
				readEntries: (resolve: (entries: FileSystemEntry[]) => void) => {
					resolve(queue.shift() ?? [])
				},
			}
		},
	} as unknown as FileSystemEntry
}

function transferOf(entries: FileSystemEntry[]): DataTransfer {
	return {
		items: entries.map((entry) => ({
			kind: "file",
			webkitGetAsEntry: () => entry,
		})),
		files: [],
	} as unknown as DataTransfer
}
