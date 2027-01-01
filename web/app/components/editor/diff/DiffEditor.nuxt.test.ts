import { mountSuspended } from "@nuxt/test-utils/runtime"
import {
	Editor as TiptapEditor,
	type Editor,
	type JSONContent,
} from "@tiptap/core"
import Collaboration from "@tiptap/extension-collaboration"
import Text from "@tiptap/extension-text"
import type { Node as PMNode } from "@tiptap/pm/model"
import { prosemirrorJSONToYXmlFragment } from "@tiptap/y-tiptap"
import {
	enableAutoUnmount,
	flushPromises,
	type VueWrapper,
} from "@vue/test-utils"
import { afterEach, beforeEach, describe, it, onTestFinished, vi } from "vitest"
import * as Y from "yjs"
import DiffEditor from "./DiffEditor.vue"
import { DIFF_RECOMPUTE_TX_META } from "./diff-content-lock"
import { DiffStatus } from "./position-map"
import {
	DOCUMENT_PARTS,
	paragraph as paragraphJSON,
	TEXT_PLACES,
} from "./test-helpers"
import { ContentDocument } from "../blocks/document"
import { LEGACY_METRIC_GRID_NAME } from "../blocks/node-names"
import { NodeComment } from "../comments/node-comment-extension"
import { contentExtensionsWithIDs } from "../schema-extensions"
import { doc } from "../test-helpers"
import CommentIndicatorContainer from "../comments/CommentIndicatorContainer.vue"
import TextBubbleMenu from "../TextBubbleMenu.vue"
import BlockHandle from "../drag-handle/BlockHandle.vue"
import { stubThemeColorContext } from "../test-helpers/theme"
import {
	clearQueryCache,
	disposeMockEndpoints,
	makeXid,
	mockEndpoint,
	seedQueryData,
} from "~/composables/api/test-helpers"
import {
	emitFrom,
	mountUnderTooltipProvider,
	seedAuthOrganization,
	seedAuthSession,
	seedDocumentRole,
	stubViewportMatches,
	t,
	WAIT_FOR_OPTIONS,
} from "~/components/test-helpers"
import type {
	DocumentComment,
	DocumentCommentCreateRequest,
} from "~/utils/api/comment"

const DOCUMENT_ID = makeXid("doc")
const BRANCH_ID = makeXid("branch")
const ME = makeXid("usme")
const COMMENT_ID = makeXid("cmt")

// the comment renderer drives its own tiptap instances and comment
// requests; the diff editor's contract with it is which of its actions
// it forwards
const childStubs = {
	CommentRenderer: true,
}

function paragraph(text: string) {
	const elem = new Y.XmlElement("paragraph")
	elem.insert(0, [new Y.XmlText(text)])

	return elem
}

function branchDoc(...texts: string[]): Y.Doc {
	const ydoc = new Y.Doc()
	ydoc.getXmlFragment("content").insert(0, texts.map(paragraph))

	return ydoc
}

function mountDiff(target: Y.Doc, active: Y.Doc) {
	return mountSuspended(DiffEditor, {
		props: {
			targetBranchYdoc: target,
			activeBranchYdoc: active,
			activeBranchHooks: [],
			targetBranchHooks: [],
			contentEditor: {} as unknown as Editor,
		},
		global: { stubs: childStubs },
	})
}

function diffEditorOf(wrapper: VueWrapper) {
	return wrapper.findComponent(TextBubbleMenu).props("editor") as {
		commands: Record<string, (...args: unknown[]) => boolean>
	}
}

// tiptap rebuilds editor.commands on every access, so a spy on one of
// them would never be the object the component calls
function watchCommands(editor: {
	commands: Record<string, (...args: unknown[]) => boolean>
}): [string, unknown[]][] {
	const called: [string, unknown[]][] = []
	const real = editor.commands
	const proxy = new Proxy(real, {
		get(target, name: string | symbol) {
			return (...args: unknown[]) => {
				called.push([String(name), args])

				const command = target[String(name)]

				return command ? command(...args) : false
			}
		},
	})

	Object.defineProperty(editor, "commands", {
		get: () => proxy,
		configurable: true,
	})

	return called
}

// the editor store, the editable flag and the viewport stub are shared
// app-wide, so these tests cannot interleave
describe("<DiffEditor>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	beforeEach(() => {
		stubThemeColorContext()
		stubViewportMatches(true)
		clearQueryCache()
		useEditorMeta().setEditable(true)
		useEditorStore().updateActiveDocumentId(DOCUMENT_ID)
		useEditorStore().updateActiveBranchId(BRANCH_ID)
		useEditorStore().setReviewableDiffActive(true)
	})

	it("shows the content of both branches merged", async ({ expect }) => {
		const wrapper = await mountDiff(
			branchDoc("kept", "removed"),
			branchDoc("kept", "added"),
		)

		await vi.waitFor(() => {
			expect(wrapper.text()).toContain("kept")
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.text()).toContain("removed")
		expect(wrapper.text()).toContain("added")
	})

	it("shows nothing for two empty branches", async ({ expect }) => {
		const wrapper = await mountDiff(new Y.Doc(), new Y.Doc())

		await vi.waitFor(() => {
			expect(wrapper.find(".ProseMirror").exists()).toBe(true)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.get(".ProseMirror").text()).toBe("")
	})

	it("renders the diff read-only", async ({ expect }) => {
		const wrapper = await mountDiff(branchDoc("kept"), branchDoc("kept"))

		await vi.waitFor(() => {
			expect(wrapper.find(".ProseMirror").exists()).toBe(true)
		}, WAIT_FOR_OPTIONS)
		expect(wrapper.classes()).toContain("editor-not-editable")
	})

	it("offers a bubble menu limited to commenting", async ({ expect }) => {
		const wrapper = await mountDiff(branchDoc("kept"), branchDoc("kept"))

		await vi.waitFor(() => {
			expect(wrapper.findComponent(TextBubbleMenu).exists()).toBe(true)
		}, WAIT_FOR_OPTIONS)
		expect(
			wrapper.findComponent(TextBubbleMenu).props("diffContext"),
		).toBeDefined()
	})

	it("offers the block handle over the merged content", async ({ expect }) => {
		const wrapper = await mountDiff(branchDoc("kept"), branchDoc("kept"))

		await vi.waitFor(() => {
			expect(wrapper.findComponent(BlockHandle).exists()).toBe(true)
		}, WAIT_FOR_OPTIONS)
	})

	it("highlights the node a comment indicator points at", async ({
		expect,
	}) => {
		const wrapper = await mountDiff(branchDoc("kept"), branchDoc("kept"))
		await vi.waitFor(() => {
			expect(wrapper.findComponent(TextBubbleMenu).exists()).toBe(true)
		}, WAIT_FOR_OPTIONS)
		const called = watchCommands(diffEditorOf(wrapper))

		emitFrom(
			wrapper,
			CommentIndicatorContainer,
			"comment-hover-change",
			"node",
			"comment-1",
			true,
		)
		await nextTick()

		expect(called).toEqual([
			["setNodeCommentForcedHighlight", ["comment-1", true]],
		])
	})

	it("highlights the text a comment indicator points at", async ({
		expect,
	}) => {
		const wrapper = await mountDiff(branchDoc("kept"), branchDoc("kept"))
		await vi.waitFor(() => {
			expect(wrapper.findComponent(TextBubbleMenu).exists()).toBe(true)
		}, WAIT_FOR_OPTIONS)
		const called = watchCommands(diffEditorOf(wrapper))

		emitFrom(
			wrapper,
			CommentIndicatorContainer,
			"comment-hover-change",
			"text",
			"comment-1",
			false,
		)
		await nextTick()

		expect(called).toEqual([
			["setCommentMarkForcedHighlight", ["comment-1", false]],
		])
	})

	it("stops the diff once it is taken down", async ({ expect }) => {
		const wrapper = await mountDiff(branchDoc("kept"), branchDoc("kept"))
		await vi.waitFor(() => {
			expect(wrapper.findComponent(TextBubbleMenu).exists()).toBe(true)
		}, WAIT_FOR_OPTIONS)
		wrapper.unmount()

		expect(wrapper.findComponent(TextBubbleMenu).exists()).toBe(false)
	})

	// the tests drive the real comment renderer over two real branches. A
	// comment on removed content exists only as data on the server, so each
	// test closes the diff and opens it again before it looks.
	describe("when a change is commented on", () => {
		beforeEach(() => {
			useEditorStore().updateActiveDocumentId(DOCUMENT_ID)
			useWebSocketStateStore().state = null
			seedDocumentRole(DOCUMENT_ID, "admin")
			seedAuthSession({ id: ME, name: "Me" })
			seedAuthOrganization({
				members: [{ userId: ME, user: { name: "Me", image: undefined } }],
			})
			seedComments([])
		})

		afterEach(() => {
			disposeMockEndpoints()
		})

		it.for(TEXT_PLACES)(
			"keeps the comment on words removed from $name",
			async ({ build }, { expect }) => {
				const branches = openBranches(
					build("keep old tail"),
					build("keep new tail"),
				)
				const draft = branches.content.getText()

				await commentOnText(branches, "old")
				const diff = await openDiff(branches)

				expect(commentedText(diff.state.doc)).toBe("old")
				expect(commentedText(branches.content.state.doc)).toBe("")
				expect(branches.content.getText()).toBe(draft)
			},
		)

		it.for(TEXT_PLACES)(
			"keeps the comment on words added to $name",
			async ({ build }, { expect }) => {
				const branches = openBranches(
					build("keep old tail"),
					build("keep new tail"),
				)

				await commentOnText(branches, "new")
				const diff = await openDiff(branches)

				expect(commentedText(diff.state.doc)).toBe("new")
				expect(commentedText(branches.content.state.doc)).toBe("new")
			},
		)

		it.for(TEXT_PLACES)(
			"keeps the comment across kept, removed and added words in $name",
			async ({ build }, { expect }) => {
				const branches = openBranches(
					build("keep old tail"),
					build("keep new tail"),
				)

				await commentOnText(branches, "keep oldnew tail")
				const diff = await openDiff(branches)

				expect(commentedText(diff.state.doc)).toBe("keep oldnew tail")
				expect(commentedText(branches.content.state.doc)).toBe("keep new tail")
			},
		)

		it.for(DOCUMENT_PARTS.filter((part) => part.text))(
			"keeps the comment on text inside $name that was removed",
			async ({ build, text = "" }, { expect }) => {
				const branches = openBranches(
					withIntro(build(true)),
					withIntro(build(false)),
				)
				const draft = branches.content.getText()

				await commentOnText(branches, text)
				const diff = await openDiff(branches)

				expect(commentedText(diff.state.doc)).toBe(text)
				expect(commentedText(branches.content.state.doc)).toBe("")
				expect(branches.content.getText()).toBe(draft)
			},
		)

		it.for(DOCUMENT_PARTS.filter((part) => part.text))(
			"keeps the comment on text inside $name that was added",
			async ({ build, text = "" }, { expect }) => {
				const branches = openBranches(
					withIntro(build(false)),
					withIntro(build(true)),
				)

				await commentOnText(branches, text)
				const diff = await openDiff(branches)

				expect(commentedText(diff.state.doc)).toBe(text)
				expect(commentedText(branches.content.state.doc)).toBe(text)
			},
		)

		it.for(DOCUMENT_PARTS.filter((part) => part.uid))(
			"keeps the comment on $name that was removed",
			async ({ build, uid = "" }, { expect }) => {
				const branches = openBranches(
					withIntro(build(true)),
					withIntro(build(false)),
				)

				await commentOnBlock(branches, uid)
				const diff = await openDiff(branches)

				expect(commentedBlocks(diff.state.doc)).toEqual([uid])
				expect(commentedBlocks(branches.content.state.doc)).toEqual([])
			},
		)

		it.for(DOCUMENT_PARTS.filter((part) => part.uid))(
			"keeps the comment on $name that was added",
			async ({ build, uid = "" }, { expect }) => {
				const branches = openBranches(
					withIntro(build(false)),
					withIntro(build(true)),
				)

				await commentOnBlock(branches, uid)
				const diff = await openDiff(branches)

				expect(commentedBlocks(diff.state.doc)).toEqual([uid])
				expect(commentedBlocks(branches.content.state.doc)).toEqual([uid])
			},
		)

		it("keeps the comment on a block that moved on the side it was made", async ({
			expect,
		}) => {
			const [a, b] = [paragraphJSON("a", "first"), paragraphJSON("b", "second")]
			const branches = openBranches([a, b], [b, a])
			const moved = (await openDiff(branches)).state.doc
			const removedPos = findBlock(
				moved,
				(node) => node.attrs.diffStatus === DiffStatus.Removed,
			)
			const uid = moved.nodeAt(removedPos)?.attrs.uid as string

			await commentOnBlock(branches, uid, removedPos)
			const diff = await openDiff(branches)

			const commented = findBlock(
				diff.state.doc,
				(node) => node.attrs.nodeCommentId === COMMENT_ID,
			)
			expect(diff.state.doc.nodeAt(commented)?.attrs.diffStatus).toBe(
				DiffStatus.Removed,
			)
			expect(commentedBlocks(diff.state.doc)).toEqual([uid])
			expect(commentedBlocks(branches.content.state.doc)).toEqual([])
		})

		it("keeps the comment across several blocks with different changes", async ({
			expect,
		}) => {
			const branches = openBranches(
				[
					paragraphJSON("a", "first line"),
					paragraphJSON("b", "gone line"),
					paragraphJSON("c", "keep old tail"),
				],
				[paragraphJSON("a", "first line"), paragraphJSON("c", "keep new tail")],
			)

			await commentOnText(branches, "line", "tail")
			const diff = await openDiff(branches)

			expect(commentedText(diff.state.doc)).toBe(
				"line" + "gone line" + "keep oldnew tail",
			)
			expect(commentedText(branches.content.state.doc)).toBe(
				"line" + "keep new tail",
			)
		})

		it("keeps the comment that starts in removed text and ends in kept text", async ({
			expect,
		}) => {
			const branches = openBranches(
				[paragraphJSON("a", "gone line"), paragraphJSON("b", "kept line")],
				[paragraphJSON("b", "kept line")],
			)

			await commentOnText(branches, "gone", "kept")
			const diff = await openDiff(branches)

			expect(commentedText(diff.state.doc)).toBe("gone line" + "kept")
			expect(commentedText(branches.content.state.doc)).toBe("kept")
		})

		it("keeps the comment on removed words once their whole block is removed", async ({
			expect,
		}) => {
			const [place] = TEXT_PLACES.filter(({ name }) => name === "a callout")
			const branches = openBranches(
				withIntro(place?.build("keep old tail") ?? []),
				withIntro(place?.build("keep new tail") ?? []),
			)
			await commentOnText(branches, "old")

			const { state, view } = branches.content
			const callout = findBlock(
				state.doc,
				(node) => node.attrs.uid === "callout",
			)
			view.dispatch(
				state.tr.delete(
					callout,
					callout + (state.doc.nodeAt(callout)?.nodeSize ?? 0),
				),
			)
			const diff = await openDiff(branches)

			expect(commentedText(diff.state.doc)).toBe("old")
		})

		it("keeps the comment on removed words when the draft changes while it is written", async ({
			expect,
		}) => {
			const branches = openBranches(
				withIntro([paragraphJSON("p", "keep old tail")]),
				withIntro([paragraphJSON("p", "keep new tail")]),
			)
			const diff = await openDiff(branches)
			selectText(diff, "old")
			emitFrom(branches.mounted(), TextBubbleMenu, "add-thread")
			await flushPromises()

			branches.content.commands.insertContentAt(1, "a longer ")
			await vi.waitFor(() => {
				expect(diff.getText()).toContain("a longer")
			}, WAIT_FOR_OPTIONS)
			await saveComment(branches)

			expect(commentedText((await openDiff(branches)).state.doc)).toBe("old")
		})

		it("shows the draft's next change right after a comment on removed words", async ({
			expect,
		}) => {
			const [place] = TEXT_PLACES.filter(
				({ name }) => name === "a numbered list",
			)
			const branches = openBranches(
				withIntro(place?.build("keep old tail") ?? []),
				withIntro(place?.build("keep new tail") ?? []),
			)
			const diff = await openDiff(branches)
			selectText(diff, "old")
			emitFrom(branches.mounted(), TextBubbleMenu, "add-thread")
			await flushPromises()

			branches.content.commands.insertContentAt(1, "now ")

			await vi.waitFor(() => {
				expect(diff.getText()).toContain("now")
			}, WAIT_FOR_OPTIONS)
		})

		it.for(["before", "after"])(
			"shows a teammate's edit made right %s a comment starts on draft text",
			async (when, { expect }) => {
				const branches = openBranches(
					withIntro([paragraphJSON("p", "keep old tail")]),
					withIntro([paragraphJSON("p", "keep new tail")]),
				)
				const diff = await openDiff(branches)
				const edit = () => {
					branches.draft
						.getXmlFragment("content")
						.insert(0, [paragraph("from a teammate")])
				}
				selectText(diff, "new")

				if (when === "before") {
					edit()
				}

				emitFrom(branches.mounted(), TextBubbleMenu, "add-thread")
				if (when === "after") {
					edit()
				}

				await vi.waitFor(() => {
					expect(diff.getText()).toContain("from a teammate")
				}, WAIT_FOR_OPTIONS)
				expect(diff.getText()).toContain("keep oldnew tail")
			},
		)

		it("does not redraw the changes for the comment's own write", async ({
			expect,
		}) => {
			const branches = openBranches(
				withIntro([paragraphJSON("p", "keep old tail")]),
				withIntro([paragraphJSON("p", "keep new tail")]),
			)
			const diff = await openDiff(branches)
			let redraws = 0
			diff.on("transaction", ({ transaction }) => {
				if (transaction.getMeta(DIFF_RECOMPUTE_TX_META)) {
					redraws++
				}
			})
			vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] })
			onTestFinished(() => {
				vi.useRealTimers()
			})

			selectText(diff, "new")
			emitFrom(branches.mounted(), TextBubbleMenu, "add-thread")
			await flushPromises()
			await saveComment(branches)
			// longer than a redraw ever waits after a change
			vi.advanceTimersByTime(2000)

			expect(commentedText(branches.content.state.doc)).toBe("new")
			expect(redraws).toBe(0)
		})

		it.for(["new", "keep", "keep oldnew tail"])(
			"removes the highlight from '%s' once a teammate resolves the comment just made",
			async (text, { expect }) => {
				const branches = openBranches(
					withIntro([paragraphJSON("p", "keep old tail")]),
					withIntro([paragraphJSON("p", "keep new tail")]),
				)
				await commentOnText(branches, text)
				const diff = shownDiff(branches)
				expect(commentedText(diff.state.doc)).toBe(text)

				branches.content.commands.removeCommentMark(COMMENT_ID)
				seedComments([])

				await vi.waitFor(() => {
					expect(commentedText(diff.state.doc)).toBe("")
				}, WAIT_FOR_OPTIONS)
			},
		)

		it("keeps the comment on a block that is removed while it is written", async ({
			expect,
		}) => {
			const branches = openBranches(
				withIntro([paragraphJSON("p", "kept line")]),
				withIntro([paragraphJSON("p", "kept line")]),
			)
			const diff = await openDiff(branches)
			emitFrom(
				branches.mounted(),
				BlockHandle,
				"add-node-comment",
				findBlock(diff.state.doc, (node) => node.attrs.uid === "p"),
			)
			await flushPromises()

			await removeFromDraft(branches, "p")
			await saveComment(branches)

			await vi.waitFor(() => {
				expect(commentedBlocks(diff.state.doc)).toEqual(["p"])
			}, WAIT_FOR_OPTIONS)
			expect(commentedBlocks((await openDiff(branches)).state.doc)).toEqual([
				"p",
			])
		})

		it.for([
			{ selected: "keep", kept: "keep" },
			{ selected: "old", kept: "old" },
			{ selected: "keep oldnew tail", kept: "keep old tail" },
		])(
			"keeps the comment on '$selected' when its block is removed while it is written",
			async ({ selected, kept }, { expect }) => {
				const branches = openBranches(
					withIntro([paragraphJSON("p", "keep old tail")]),
					withIntro([paragraphJSON("p", "keep new tail")]),
				)
				const diff = await openDiff(branches)
				selectText(diff, selected)
				emitFrom(branches.mounted(), TextBubbleMenu, "add-thread")
				await flushPromises()

				await removeFromDraft(branches, "p")
				await saveComment(branches)

				await vi.waitFor(() => {
					expect(commentedText(diff.state.doc)).toBe(kept)
				}, WAIT_FOR_OPTIONS)
				expect(commentedText((await openDiff(branches)).state.doc)).toBe(kept)
			},
		)

		it("removes the highlight from removed text once a teammate resolves the comment", async ({
			expect,
		}) => {
			const branches = openBranches(
				withIntro([paragraphJSON("p", "keep old tail")]),
				withIntro([paragraphJSON("p", "keep new tail")]),
			)
			await commentOnText(branches, "old")
			const diff = await openDiff(branches)
			expect(commentedText(diff.state.doc)).toBe("old")

			seedComments([])
			await flushPromises()

			expect(commentedText(diff.state.doc)).toBe("")
		})

		it("removes the highlight from a removed block once a teammate resolves the comment", async ({
			expect,
		}) => {
			const branches = openBranches(
				withIntro([paragraphJSON("p", "gone line")]),
				withIntro([]),
			)
			await commentOnBlock(branches, "p")
			const diff = await openDiff(branches)
			expect(commentedBlocks(diff.state.doc)).toEqual(["p"])

			seedComments([])
			await flushPromises()

			expect(commentedBlocks(diff.state.doc)).toEqual([])
		})

		it("closes the open thread once a teammate resolves its comment", async ({
			expect,
		}) => {
			const branches = openBranches(
				withIntro([paragraphJSON("p", "keep old tail")]),
				withIntro([paragraphJSON("p", "keep new tail")]),
			)
			await commentOnText(branches, "old")
			await openDiff(branches)
			const wrapper = branches.mounted()
			emitFrom(
				wrapper,
				CommentIndicatorContainer,
				"open-comment",
				"text",
				COMMENT_ID,
			)
			await vi.waitFor(() => {
				expect(wrapper.find(".z-popover").exists()).toBe(true)
			}, WAIT_FOR_OPTIONS)

			seedComments([])
			await flushPromises()

			expect(wrapper.find(".z-popover").exists()).toBe(false)
		})

		it("restores the whole highlight when the comment could not be resolved", async ({
			expect,
		}) => {
			const branches = openBranches(
				withIntro([paragraphJSON("p", "keep old tail")]),
				withIntro([paragraphJSON("p", "keep new tail")]),
			)
			await commentOnText(branches, "keep oldnew tail")
			const diff = await openDiff(branches)
			const comments = cachedComments()

			// the list drops the comment before the server answers, and gets it
			// back when the server refuses
			seedComments([])
			await flushPromises()
			seedComments(comments)
			await flushPromises()

			expect(commentedText(diff.state.doc)).toBe("keep oldnew tail")
		})

		it("covers every block the editor can hold", ({ expect }) => {
			const covered = new Set<string>()
			const collect = (node: JSONContent) => {
				covered.add(node.type ?? "")
				node.content?.forEach(collect)
			}
			TEXT_PLACES.forEach(({ build }) => {
				build("text").forEach(collect)
			})
			DOCUMENT_PARTS.forEach(({ build }) => {
				build(true).forEach(collect)
			})

			const { schema } = openBranches(
				[paragraphJSON("p", "text")],
				[paragraphJSON("p", "text")],
			).content

			// the editor turns a legacy grid into a block grid
			expect(
				Object.keys(schema.nodes).filter(
					(name) =>
						!covered.has(name) &&
						!["doc", "text", LEGACY_METRIC_GRID_NAME].includes(name),
				),
			).toEqual([])
		})
	})
})

interface Branches {
	main: Y.Doc
	draft: Y.Doc
	// the draft's own editor, which stays open under the diff
	content: Editor
	// the open diff
	mounted: () => VueWrapper
	show: (wrapper: VueWrapper) => void
	close: () => void
}

function withIntro(blocks: JSONContent[]): JSONContent[] {
	return [paragraphJSON("intro", "intro"), ...blocks]
}

// openBranches builds both branches and the draft's editor, which writes
// to the draft as the app's own editor does
function openBranches(main: JSONContent[], draft: JSONContent[]): Branches {
	const extensions = contentExtensionsWithIDs(t, false, {})
	const nodeTypes = extensions
		.filter((extension) => extension.type === "node")
		.map((extension) => extension.name)
	const draftDoc = new Y.Doc()
	const content = new TiptapEditor({
		extensions: [
			ContentDocument,
			Text,
			...extensions,
			NodeComment.configure({ types: nodeTypes }),
			Collaboration.configure({ document: draftDoc, field: "content" }),
		],
	})
	const mainDoc = new Y.Doc()

	for (const [ydoc, blocks] of [
		[mainDoc, main],
		[draftDoc, draft],
	] as const) {
		// a block in the wrong place would be dropped without a word
		content.schema.nodeFromJSON(doc(...blocks)).check()
		prosemirrorJSONToYXmlFragment(
			content.schema,
			doc(...blocks),
			ydoc.getXmlFragment("content"),
		)
	}

	onTestFinished(() => {
		content.destroy()
	})

	let wrapper: VueWrapper | null = null

	return {
		main: mainDoc,
		draft: draftDoc,
		content: content,
		mounted: () => {
			if (!wrapper) {
				throw new Error("the diff is not open")
			}

			return wrapper
		},
		show: (next) => {
			wrapper = next
		},
		close: () => {
			wrapper?.unmount()
			wrapper = null
		},
	}
}

// openDiff shows the changes. An open diff is closed first, the way the
// switch in the document's header does it.
async function openDiff(branches: Branches): Promise<Editor> {
	branches.close()

	const wrapper = await mountUnderTooltipProvider(DiffEditor, {
		props: {
			targetBranchYdoc: branches.main,
			activeBranchYdoc: branches.draft,
			activeBranchHooks: [],
			targetBranchHooks: [],
			contentEditor: branches.content,
		},
	})
	branches.show(wrapper)
	await flushPromises()

	return wrapper.findComponent(TextBubbleMenu).props("editor") as Editor
}

function shownDiff(branches: Branches): Editor {
	return branches
		.mounted()
		.findComponent(TextBubbleMenu)
		.props("editor") as Editor
}

// removeFromDraft deletes a block of the draft and waits until the open
// diff shows it as removed
async function removeFromDraft(branches: Branches, uid: string) {
	const { state, view } = branches.content
	const pos = findBlock(state.doc, (node) => node.attrs.uid === uid)
	view.dispatch(
		state.tr.delete(pos, pos + (state.doc.nodeAt(pos)?.nodeSize ?? 0)),
	)

	await vi.waitFor(() => {
		findBlock(
			shownDiff(branches).state.doc,
			(node) =>
				node.attrs.uid === uid && node.attrs.diffStatus === DiffStatus.Removed,
		)
	}, WAIT_FOR_OPTIONS)
}

// commentOnText comments on the text from the start of the first match to
// the end of the last one
async function commentOnText(branches: Branches, first: string, last = first) {
	selectText(await openDiff(branches), first, last)
	emitFrom(branches.mounted(), TextBubbleMenu, "add-thread")
	await flushPromises()
	await saveComment(branches)
}

async function commentOnBlock(branches: Branches, uid: string, at?: number) {
	const diff = await openDiff(branches)
	const pos = at ?? findBlock(diff.state.doc, (node) => node.attrs.uid === uid)
	emitFrom(branches.mounted(), BlockHandle, "add-node-comment", pos)
	await flushPromises()
	await saveComment(branches)
}

// saveComment writes the open thread's first comment. The server stand-in
// keeps what the app sends, as the real one does.
async function saveComment(branches: Branches) {
	const saved: DocumentComment[] = []
	const url = `/api/documents/${DOCUMENT_ID}/comments`
	mockEndpoint("POST", url, ({ body }) => {
		const req = body as DocumentCommentCreateRequest
		const comment = {
			id: COMMENT_ID,
			organizationId: "org",
			documentId: DOCUMENT_ID,
			branchId: BRANCH_ID,
			anchorBlockId: req.anchorBlockID,
			userId: ME,
			resolved: false,
			content: req.content,
			createdAt: "2026-01-01T00:00:00Z",
			diffDeletionContext: req.diffDeletionContext ?? null,
			replies: [],
		}
		saved.push(comment)

		return comment
	})
	mockEndpoint("GET", url, () => saved)

	const wrapper = branches.mounted()
	const field = await vi.waitFor(() => {
		const { element } = wrapper.get<Element & { editor?: Editor }>(
			'.z-popover .ProseMirror[contenteditable="true"]',
		)
		if (!element.editor) {
			throw new Error("the comment field is not ready")
		}

		return element.editor
	}, WAIT_FOR_OPTIONS)
	field.commands.setContent("a comment")

	await vi.waitFor(async () => {
		const button = wrapper
			.findAll(".z-popover button")
			.find(
				(candidate) =>
					candidate.text() === t("editor.comment-thread.comment-button"),
			)
		if (saved.length === 0) {
			await button?.trigger("click")
			throw new Error("the comment has not been sent yet")
		}
	}, WAIT_FOR_OPTIONS)
	await vi.waitFor(() => {
		if (wrapper.html().includes("pending-")) {
			throw new Error("the comment has not been saved yet")
		}
	}, WAIT_FOR_OPTIONS)
}

function seedComments(comments: DocumentComment[]) {
	seedQueryData(["documents", DOCUMENT_ID, "comments", BRANCH_ID], comments)
}

function cachedComments(): DocumentComment[] {
	return (
		useQueryCache().getQueryData<DocumentComment[]>([
			"documents",
			DOCUMENT_ID,
			"comments",
			BRANCH_ID,
		]) ?? []
	)
}

function selectText(editor: Editor, first: string, last = first) {
	const starts: number[] = []
	const ends: number[] = []

	editor.state.doc.descendants((node, pos) => {
		if (!node.isTextblock) {
			return
		}

		const start = node.textContent.indexOf(first)
		const end = node.textContent.lastIndexOf(last)
		if (start !== -1) {
			starts.push(pos + 1 + start)
		}

		if (end !== -1) {
			ends.push(pos + 1 + end + last.length)
		}
	})

	const from = starts[0]
	const to = ends.at(-1)
	if (from === undefined || to === undefined) {
		throw new Error(`the diff does not show "${first}" and "${last}"`)
	}

	editor.commands.setTextSelection({ from: from, to: to })
}

function findBlock(root: PMNode, matches: (node: PMNode) => boolean): number {
	const found: number[] = []
	root.descendants((node, pos) => {
		if (matches(node)) {
			found.push(pos)
		}
	})

	if (found[0] === undefined) {
		throw new Error("no such block in the document")
	}

	return found[0]
}

// all the text that carries the saved comment
function commentedText(root: PMNode): string {
	const texts: string[] = []
	root.descendants((node) => {
		if (node.marks.some((mark) => mark.attrs.commentId === COMMENT_ID)) {
			texts.push(node.text ?? "")
		}
	})

	return texts.join("")
}

function commentedBlocks(root: PMNode): unknown[] {
	const uids: unknown[] = []
	root.descendants((node) => {
		if (node.attrs.nodeCommentId === COMMENT_ID) {
			uids.push(node.attrs.uid)
		}
	})

	return uids
}
