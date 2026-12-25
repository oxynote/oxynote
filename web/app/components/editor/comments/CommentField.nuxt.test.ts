import { mountSuspended } from "@nuxt/test-utils/runtime"
import { Editor } from "@tiptap/vue-3"
import { enableAutoUnmount, type VueWrapper } from "@vue/test-utils"
import { afterEach, describe, it, onTestFinished } from "vitest"
import { h } from "vue"
import CommentField from "./CommentField.vue"
import { CommentExtensions } from "./utils"
import { CODE_BLOCK_NAME } from "../blocks/node-names"
import { stubThemeColorContext } from "../test-helpers/theme"
import { at, renderedIconNames } from "~/components/test-helpers"

function makeFieldEditor(content: string): Editor {
	const element = document.createElement("div")
	document.body.appendChild(element)

	const editor = new Editor({
		element: element,
		extensions: CommentExtensions,
		content: content,
	})
	onTestFinished(() => {
		editor.destroy()
	})

	return editor
}

function selectAll(target: Editor) {
	target.commands.setTextSelection({
		from: 1,
		to: target.state.doc.content.size - 1,
	})
}

function mountField(target: Editor): Promise<VueWrapper> {
	return mountSuspended(CommentField, {
		props: { editor: target },
		slots: { default: () => h("button", "Reply") },
	})
}

async function clickIcon(wrapper: VueWrapper, icon: string) {
	await at(
		wrapper.findAll("button"),
		renderedIconNames(wrapper).indexOf(icon),
	).trigger("click")
}

// the toolbar focuses its editor, and the document has one focus, so
// tests that click it cannot run side by side.
describe("<CommentField>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)

	it("offers the formatting commands in order before its actions", async ({
		expect,
	}) => {
		const wrapper = await mountField(makeFieldEditor("<p>hello</p>"))

		expect
			.soft(renderedIconNames(wrapper))
			.toEqual([
				"lucide:bold",
				"lucide:italic",
				"lucide:underline",
				"lucide:strikethrough",
				"lucide:quote",
				"lucide:code",
				"lucide:square-code",
			])
		expect.soft(wrapper.findAll("button").at(-1)?.text()).toBe("Reply")
	})

	it.for([
		{ icon: "lucide:bold", name: "bold" },
		{ icon: "lucide:italic", name: "italic" },
		{ icon: "lucide:underline", name: "underline" },
		{ icon: "lucide:strikethrough", name: "strike" },
		{ icon: "lucide:quote", name: "blockquote" },
		{ icon: "lucide:code", name: "code" },
	])("applies $name to the selection", async ({ icon, name }, { expect }) => {
		const target = makeFieldEditor("<p>hello world</p>")
		selectAll(target)
		const wrapper = await mountField(target)
		await clickIcon(wrapper, icon)

		expect(target.isActive(name)).toBe(true)
	})

	it("turns the selected text into a code block", async ({ expect }) => {
		stubThemeColorContext()
		const target = makeFieldEditor("<p>hello world</p>")
		target.commands.setTextSelection({ from: 1, to: 6 })
		const wrapper = await mountField(target)
		await clickIcon(wrapper, "lucide:square-code")

		const block = target.state.doc.content.content.find(
			(node) => node.type.name === CODE_BLOCK_NAME,
		)
		expect(block?.textContent).toBe("hello")
	})

	it("marks the formatting already applied to the selection", async ({
		expect,
	}) => {
		const target = makeFieldEditor("<p><strong>hello</strong></p>")
		selectAll(target)
		const wrapper = await mountField(target)

		expect(at(wrapper.findAll("button"), 0).attributes("data-status")).toBe(
			"active",
		)
	})
})
