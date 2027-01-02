<script lang="ts" setup>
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
import { showToastMessage } from "./toast"
import type { DocumentImportResponse } from "~/utils"
import { cn } from "#layers/ui/app/lib/utils"

const KIND_ICONS: Record<ImportSelection["kind"], string> = {
	folder: "mingcute:folder-line",
	zip: "mingcute:file-zip-line",
	file: "mingcute:document-line",
	files: "mingcute:documents-line",
}
const limit = formatImportSize(MAX_IMPORT_BYTES)

const open = defineModel<boolean>({ default: false })
const emit = defineEmits<{
	(e: "open-document", id: string): void
}>()

const { t } = useI18n({ useScope: "global" })
const { importDocuments } = useDocumentImportAPI()

const filesInputElem = useTemplateRef("filesInput")
const folderInputElem = useTemplateRef("folderInput")
// the whole dialog takes a drop, not only the zone
const dropTargetElem = useTemplateRef("dropTarget")
const selection = ref<ImportSelection | null>(null)
const phase = ref<"idle" | "uploading" | "creating">("idle")
const uploadProgress = ref(0)
const failure = ref<string | null>(null)
const report = ref<DocumentImportResponse | null>(null)
// dragenter and dragleave fire for every child the pointer crosses, so a
// count, not a flag, says when the drag has left the dialog
const dragDepth = ref(0)
let abortController: AbortController | null = null
// advances with each new choice: an opening, a pick, a drop or a clear. A
// dropped folder is read in the background, so it applies only when
// nothing came after it.
let choiceRevision = 0
const readingDrop = ref(false)
// set once the server has answered. Closing the dialog then no longer
// cancels the import, but ends the wait before the outcome shows.
let responded = false
let closedAfterResponse = false
let endWait: () => void = () => undefined

const busy = computed(() => phase.value !== "idle")
const dragging = computed(() => dragDepth.value > 0)
const selectionError = computed(() => {
	if (!selection.value) {
		return null
	}

	switch (importError(selection.value)) {
		case "too-large":
			return t("import.errors.too-large", { limit: limit })
		case "no-markdown":
			return t("import.errors.no-markdown")
		default:
			return null
	}
})
// several loose files go by the first one's name and how many follow it
const nameLabel = computed(() => {
	const current = selection.value
	if (!current) {
		return ""
	}

	const more = current.files.length - 1

	return current.kind === "files" && more > 0
		? t("import.name-and-more", { name: current.name, count: more })
		: current.name
})
const kindLabel = computed(() => {
	const current = selection.value
	if (!current) {
		return ""
	}

	return current.kind === "files"
		? t("import.kind.files", current.files.length)
		: t(`import.kind.${current.kind}`)
})
const foundLabel = computed(() => {
	const current = selection.value
	if (!current) {
		return ""
	}

	if (current.kind === "zip") {
		return t("import.found.zip")
	}

	const parts = [
		t("import.found.pages", { count: current.pages }, current.pages),
	]

	if (current.images) {
		parts.push(
			t("import.found.images", { count: current.images }, current.images),
		)
	}

	if (current.others) {
		parts.push(
			t("import.found.others", { count: current.others }, current.others),
		)
	}

	return parts.join(" · ")
})
const reportRows = computed(() =>
	report.value ? importReportRows(report.value) : [],
)
const reportCount = computed(() =>
	report.value ? importReportCount(report.value) : 0,
)

useEventListener(dropTargetElem, "dragenter", onDragEnter)
useEventListener(dropTargetElem, "dragover", onDragOver)
useEventListener(dropTargetElem, "dragleave", onDragLeave)
useEventListener(dropTargetElem, "drop", onDrop)
useEventListener("dragover", refuseOutsideDrop)
useEventListener("drop", refuseOutsideDrop)

onBeforeUnmount(() => {
	abortController?.abort()
})

// a reopened dialog starts empty. Resetting on open, not on close, keeps
// the old content while the dialog fades out.
watch(open, (value) => {
	if (value) {
		newChoice()
		selection.value = null
		failure.value = null
		report.value = null
		dragDepth.value = 0
	}
})

// while the import runs, closing the dialog cancels the import instead
function onOpenChange(value: boolean) {
	if (value) {
		return
	}

	if (busy.value && responded) {
		closedAfterResponse = true
		endWait()
		return
	}

	if (busy.value) {
		abortController?.abort()
		return
	}

	open.value = false
}

function newChoice() {
	choiceRevision++
	readingDrop.value = false
}

function choose(next: ImportSelection | null) {
	if (!next || busy.value || report.value) {
		return
	}

	selection.value = next
	failure.value = null
}

function clearSelection() {
	newChoice()
	selection.value = null
	failure.value = null
}

function onFilesChosen(event: Event, folder: boolean) {
	const input = event.target as HTMLInputElement
	newChoice()
	choose(selectionFromFiles(Array.from(input.files ?? []), folder))

	// the same pick again fires no change event otherwise
	input.value = ""
}

function carriesFiles(event: DragEvent) {
	return !!event.dataTransfer?.types.includes("Files")
}

function acceptsDrop(event: DragEvent) {
	return !busy.value && !report.value && carriesFiles(event)
}

function onDragEnter(event: DragEvent) {
	if (acceptsDrop(event)) {
		dragDepth.value++
	}
}

// a file dropped where nothing takes it opens in the tab, which would end
// a running import. So the dialog takes every file drag and refuses the
// ones it cannot use.
function onDragOver(event: DragEvent) {
	if (!event.dataTransfer || !carriesFiles(event)) {
		return
	}

	event.preventDefault()
	event.dataTransfer.dropEffect = acceptsDrop(event) ? "copy" : "none"
}

function onDragLeave(event: DragEvent) {
	if (acceptsDrop(event)) {
		dragDepth.value = Math.max(dragDepth.value - 1, 0)
	}
}

// a file dropped beside the dialog would also open in the tab. So while
// the dialog is open, the page refuses every file drop the dialog did not
// take.
function refuseOutsideDrop(event: DragEvent) {
	if (
		!open.value ||
		event.defaultPrevented ||
		!event.dataTransfer ||
		!carriesFiles(event)
	) {
		return
	}

	event.preventDefault()
	event.dataTransfer.dropEffect = "none"
}

function onDrop(event: DragEvent) {
	dragDepth.value = 0

	if (!event.dataTransfer || !carriesFiles(event)) {
		return
	}

	event.preventDefault()

	if (!acceptsDrop(event)) {
		return
	}

	newChoice()
	const revision = choiceRevision
	readingDrop.value = true

	const settle = (next: ImportSelection | null) => {
		if (revision === choiceRevision) {
			readingDrop.value = false
			choose(next)
		}
	}

	// a folder that cannot be read leaves the current choice as it is
	void selectionFromDrop(event.dataTransfer).then(settle, () => {
		settle(null)
	})
}

function failureText(err: unknown) {
	if (!(err instanceof DocumentImportError)) {
		return t("import.errors.failed")
	}

	if (err.statusCode === 0) {
		return t("import.errors.unreachable")
	}

	// the front door refuses an oversized body before the server reads it
	if (err.statusCode === 413) {
		return t("import.errors.too-many-files")
	}

	switch (err.data?.code) {
		case "import.no_markdown":
			return t("import.errors.no-markdown")
		case "import.invalid_zip":
			return t("import.errors.invalid-zip")
		case "import.too_large":
			return t("import.errors.too-many-files")
		case "import.too_many_pages":
			return t("import.errors.too-many-pages")
		case "import.too_much_text":
			return t("import.errors.too-much-text")
		case DOCUMENT_ROLE_REFUSAL_CODE:
			return t("import.errors.role")
		default:
			return t("import.errors.failed")
	}
}

async function startImport() {
	const current = selection.value
	if (!current || selectionError.value || busy.value || readingDrop.value) {
		return
	}

	const controller = new AbortController()
	abortController = controller
	failure.value = null
	uploadProgress.value = 0
	phase.value = "uploading"

	// a fast import still shows each step for a moment: the upload for 1s,
	// then the page creation for 600ms. A failure or a cancel shows at once.
	let uploaded: () => void = () => undefined
	const uploadEnd = new Promise<void>((resolve) => {
		uploaded = resolve
	})

	const request = importDocuments.mutateAsync({
		files: current.files,
		signal: controller.signal,
		onUploadProgress: (progress) => {
			uploadProgress.value = progress

			if (progress >= 1) {
				uploaded()
			}
		},
	})

	// the response also ends the upload, in case no upload event came
	request.then(
		() => {
			responded = true
			uploaded()
		},
		() => undefined,
	)

	const waitEnded = new Promise<void>((resolve) => {
		endWait = resolve
	})
	const steps = Promise.race([
		Promise.all([uploadEnd, delay(1000)]).then(() => {
			// a failed or cancelled import is no longer creating pages
			if (abortController === controller) {
				phase.value = "creating"
			}

			return delay(600)
		}),
		waitEnded,
	])

	try {
		const [response] = await Promise.all([request, steps])

		if (importReportCount(response) > 0) {
			report.value = response
			return
		}

		showToastMessage(
			"success",
			t("import.success", { count: response.pages }, response.pages),
		)

		open.value = false

		// a dialog the user closed does not take them to the page
		if (!closedAfterResponse) {
			emit("open-document", response.documentId)
		}
	} catch (err) {
		if (!controller.signal.aborted) {
			failure.value = failureText(err)
		}
	} finally {
		// a cancelled import settles after the next one may have started
		if (abortController === controller) {
			abortController = null
			responded = false
			closedAfterResponse = false
			phase.value = "idle"
		}
	}
}

function openReportedDocument() {
	if (!report.value) {
		return
	}

	open.value = false
	emit("open-document", report.value.documentId)
}
</script>
<template>
	<ShadcnUiDialog :open="open" @update:open="onOpenChange">
		<ShadcnUiDialogContent
			class="max-h-[90dvh] w-[85dvw] overflow-y-auto p-0 text-foreground sm:w-110 md:max-h-[80dvh]"
			@interact-outside="
				(event) => {
					const target = event.target as HTMLElement
					if (target?.closest('[data-sonner-toaster]')) {
						return event.preventDefault()
					}
				}
			"
		>
			<div ref="dropTarget" class="flex flex-col gap-3 p-6">
				<ShadcnUiDialogHeader>
					<ShadcnUiDialogTitle class="pr-6 text-base">
						{{
							report
								? $t(
										"import.report.title",
										{ count: report.pages },
										report.pages,
									)
								: $t("import.title")
						}}
					</ShadcnUiDialogTitle>
					<ShadcnUiButton
						variant="ghost-plain"
						class="absolute top-1/2 right-0 shrink-0 -translate-y-1/2 p-0"
						@click="onOpenChange(false)"
					>
						<Icon name="lucide:x" size="1rem" />
						<span class="sr-only">
							{{ $t("general.modal-close-screen-reader-hint") }}
						</span>
					</ShadcnUiButton>
				</ShadcnUiDialogHeader>
				<div v-if="report" class="flex flex-col gap-5">
					<ShadcnUiDialogDescription class="text-2sm">
						{{
							$t(
								"import.report.description",
								{ count: reportCount },
								reportCount,
							)
						}}
					</ShadcnUiDialogDescription>
					<ul
						class="max-h-60 overflow-y-auto rounded-md border bg-muted/50 px-3.5"
					>
						<li
							v-for="(row, index) in reportRows"
							:key="index"
							class="border-t py-2.5 text-2sm first:border-t-0"
						>
							<div v-if="'more' in row">
								{{ $t("import.report.more", { count: row.more }) }}
							</div>
							<div v-else class="font-mono break-all">
								{{
									"line" in row && row.line
										? `${row.path}:${row.line}`
										: row.path
								}}
							</div>
							<div class="mt-0.5 text-muted-foreground">
								{{
									"loss" in row
										? $t(`import.loss.${row.loss}`)
										: $t(`import.skipped.${row.skipped}`)
								}}
							</div>
						</li>
					</ul>
					<div class="flex gap-2">
						<ShadcnUiButton
							type="button"
							size="sm"
							class="text-2sm"
							@click="openReportedDocument"
						>
							{{ $t("import.report.open-button") }}
						</ShadcnUiButton>
					</div>
				</div>
				<div v-else class="flex flex-col gap-5">
					<ShadcnUiDialogDescription class="text-2sm">
						{{ $t("import.description", { limit: limit }) }}
					</ShadcnUiDialogDescription>
					<div class="flex flex-col gap-4">
						<div class="relative">
							<div
								v-if="!selection"
								class="flex min-h-25.5 flex-col items-center justify-center gap-2.5 rounded-md border border-dashed border-ring py-4 text-2sm text-muted-foreground"
							>
								{{ $t("import.zone.prompt") }}
								<div class="flex flex-col gap-1 sm:flex-row sm:gap-2">
									<ShadcnUiButton
										type="button"
										variant="outline"
										size="2sm"
										@click="filesInputElem?.click()"
									>
										<Icon name="mingcute:document-line" size="0.875rem" />
										{{ $t("import.zone.choose-files") }}
									</ShadcnUiButton>
									<ShadcnUiButton
										type="button"
										variant="outline"
										size="2sm"
										@click="folderInputElem?.click()"
									>
										<Icon name="mingcute:folder-line" size="0.875rem" />
										{{ $t("import.zone.choose-folder") }}
									</ShadcnUiButton>
								</div>
							</div>
							<div
								v-else
								class="flex min-h-25.5 flex-col overflow-hidden rounded-md border bg-muted/50"
							>
								<div class="flex h-15 shrink-0 items-center gap-3 px-3.5">
									<div
										class="flex size-9 shrink-0 items-center justify-center rounded-md border bg-background text-muted-foreground"
									>
										<Icon :name="KIND_ICONS[selection.kind]" size="1.125rem" />
									</div>
									<div class="flex min-w-0 flex-1 flex-col gap-0.5">
										<span class="truncate text-sm leading-4.5 font-medium">
											{{ nameLabel }}
										</span>
										<span
											class="truncate text-2sm leading-4 text-muted-foreground"
										>
											{{ kindLabel }}
										</span>
									</div>
									<ShadcnUiButton
										v-if="!busy"
										type="button"
										variant="ghost-plain"
										size="icon-sm"
										class="-mr-1.5 text-muted-foreground"
										@click="clearSelection"
									>
										<Icon name="lucide:x" size="1rem" />
										<span class="sr-only">
											{{ $t("import.zone.clear") }}
										</span>
									</ShadcnUiButton>
								</div>
								<div class="relative h-0.5 shrink-0 overflow-hidden bg-border">
									<div
										v-if="phase === 'uploading'"
										class="absolute inset-y-0 left-0 bg-primary transition-[width] duration-300 ease-linear motion-reduce:transition-none"
										:style="{ width: `${(uploadProgress * 100).toFixed(2)}%` }"
									/>
									<div
										v-else-if="phase === 'creating'"
										class="absolute inset-y-0 left-0 w-1/3 animate-[import-track-slide_1.4s_ease-in-out_infinite] bg-primary motion-reduce:w-full motion-reduce:animate-none"
									/>
								</div>
								<div
									:class="
										cn(
											'flex flex-1 items-start justify-between gap-3 px-3.5 py-2.75 text-2sm leading-4 text-muted-foreground',
											!busy &&
												(selectionError || failure) &&
												'text-destructive-foreground',
										)
									"
								>
									<span
										class="flex min-w-0 items-start gap-1.5"
										aria-live="polite"
									>
										<template v-if="phase === 'uploading'">
											{{ $t("import.status.uploading") }}
										</template>
										<template v-else-if="phase === 'creating'">
											<span class="truncate">
												{{ $t("import.status.creating") }}
											</span>
										</template>
										<template v-else-if="selectionError || failure">
											<Icon
												name="mingcute:close-circle-fill"
												class="mt-0.25 size-3.5 shrink-0"
											/>
											<span>{{ selectionError || failure }}</span>
										</template>
										<span v-else class="truncate">{{ foundLabel }}</span>
									</span>
									<span
										v-if="phase !== 'creating'"
										class="shrink-0 whitespace-nowrap tabular-nums"
									>
										{{
											phase === "uploading"
												? $t("import.status.uploaded", {
														loaded: formatImportAmount(
															uploadProgress * selection.bytes,
															selection.bytes,
														),
														total: formatImportSize(selection.bytes),
													})
												: formatImportSize(selection.bytes)
										}}
									</span>
								</div>
							</div>
							<Transition v-bind="defaultTransitionProps">
								<div
									v-if="dragging"
									class="absolute inset-0 rounded-md bg-background"
								>
									<div
										class="flex size-full items-center justify-center rounded-md border border-dashed border-drag-target bg-drag-target/20 text-2sm text-muted-foreground"
									>
										{{ $t("import.zone.dragging") }}
									</div>
								</div>
							</Transition>
						</div>
						<ul class="flex flex-col gap-2 text-2sm text-muted-foreground">
							<li class="flex gap-1.5">
								<Icon
									name="mingcute:folder-tree-line"
									size="0.875rem"
									class="mt-px shrink-0"
								/>
								<span class="text-pretty">{{ $t("import.info.folders") }}</span>
							</li>
							<li class="flex gap-1.5">
								<Icon
									name="mingcute:link-line"
									size="0.875rem"
									class="mt-px shrink-0"
								/>
								<span class="text-pretty">{{ $t("import.info.links") }}</span>
							</li>
							<li class="flex gap-1.5">
								<Icon
									name="mingcute:back-line"
									size="0.875rem"
									class="mt-px shrink-0"
								/>
								<span class="text-pretty">{{ $t("import.info.undo") }}</span>
							</li>
						</ul>
					</div>
					<div class="flex gap-2">
						<ShadcnUiButton
							type="button"
							size="sm"
							class="text-2sm"
							:disabled="!selection || !!selectionError || busy || readingDrop"
							@click="startImport"
						>
							<Icon
								v-show="busy"
								name="svg-spinners:blocks-shuffle-3"
								class="size-3"
							/>
							{{
								busy
									? $t("import.importing-button")
									: failure
										? $t("import.retry-button")
										: $t("import.import-button")
							}}
						</ShadcnUiButton>
						<ShadcnUiButton
							type="button"
							size="sm"
							variant="secondary"
							class="text-2sm"
							@click="onOpenChange(false)"
						>
							{{ $t("import.cancel-button") }}
						</ShadcnUiButton>
					</div>
					<input
						ref="filesInput"
						type="file"
						multiple
						class="hidden"
						:aria-label="$t('import.zone.choose-files')"
						@change="onFilesChosen($event, false)"
					/>
					<input
						ref="folderInput"
						type="file"
						webkitdirectory
						class="hidden"
						:aria-label="$t('import.zone.choose-folder')"
						@change="onFilesChosen($event, true)"
					/>
				</div>
			</div>
		</ShadcnUiDialogContent>
	</ShadcnUiDialog>
</template>
