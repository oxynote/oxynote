import { describe, it } from "vitest"
import * as Y from "yjs"
import type { PMNode } from "./operations.js"
import { patchElement } from "./patch.js"
import { textParagraph } from "./test-helpers.js"
import { fromXmlElement, replaceYdocContent } from "./ydocument.js"

function callout(icon: string, ...content: PMNode[]): PMNode {
	return { type: "calloutBlock", attrs: { uid: "c", icon }, content }
}

// attached returns the live element of a document holding block.
function attached(block: PMNode): Y.XmlElement {
	const doc = new Y.Doc()
	replaceYdocContent(doc, {
		name: "Runbook",
		content: { type: "doc", content: [block] },
		icon: "",
	})

	return doc.getXmlFragment("content").get(0) as Y.XmlElement
}

// patched patches the element of a document holding live into next,
// returning it with its children from before the patch.
function patched(live: PMNode, next: PMNode) {
	const element = attached(live)
	const before = element.toArray()

	patchElement(element, fromXmlElement(element), next)

	return { element, before, after: element.toArray() }
}

describe("patchElement", () => {
	it("keeps the children it does not change", ({ expect }) => {
		const { element, before, after } = patched(
			callout(
				"lucide:zap",
				textParagraph("a", "one"),
				textParagraph("b", "two"),
			),
			callout(
				"lucide:zap",
				textParagraph("a", "one"),
				textParagraph("b", "TWO"),
			),
		)

		expect.soft(after[0]).toBe(before[0])
		expect.soft(after[1]).toBe(before[1])
		expect.soft(fromXmlElement(element)).toEqual(
			fromXmlElement(
				attached(
					callout(
						"lucide:zap",
						textParagraph("a", "one"),
						textParagraph("b", "TWO"),
					),
				),
			),
		)
	})

	it("inserts new children and deletes dropped ones", ({ expect }) => {
		const { element, before, after } = patched(
			callout(
				"lucide:zap",
				textParagraph("a", "one"),
				textParagraph("b", "two"),
			),
			callout(
				"lucide:zap",
				textParagraph("n", "new"),
				textParagraph("b", "two"),
			),
		)

		expect.soft(after[1]).toBe(before[1])
		expect.soft(
			after.map((el) =>
				(el as Y.XmlElement).getAttribute("uid"),
			),
		).toEqual(["n", "b"])
		expect.soft(element.toJSON()).toContain(">new<")
	})

	it("writes a moved child again where it now sits", ({ expect }) => {
		const { before, after } = patched(
			callout(
				"lucide:zap",
				textParagraph("a", "one"),
				textParagraph("b", "two"),
			),
			callout(
				"lucide:zap",
				textParagraph("b", "two"),
				textParagraph("a", "one"),
			),
		)

		expect.soft(after[1]).toBe(before[0])
		expect.soft(after[0]).not.toBe(before[1])
		expect.soft(
			after.map((el) =>
				(el as Y.XmlElement).getAttribute("uid"),
			),
		).toEqual(["b", "a"])
	})

	it("writes a child that changed type again", ({ expect }) => {
		const heading: PMNode = {
			type: "heading",
			attrs: { uid: "a", level: 2 },
			content: [{ type: "text", text: "one" }],
		}
		const { element, before, after } = patched(
			callout(
				"lucide:zap",
				textParagraph("a", "one"),
				textParagraph("b", "two"),
			),
			callout(
				"lucide:zap",
				heading,
				textParagraph("b", "two"),
			),
		)

		expect.soft(after[0]).not.toBe(before[0])
		expect.soft(after[1]).toBe(before[1])
		expect.soft(fromXmlElement(element)).toEqual(
			fromXmlElement(
				attached(
					callout(
						"lucide:zap",
						heading,
						textParagraph("b", "two"),
					),
				),
			),
		)
	})

	it("writes a container that changed type again", ({ expect }) => {
		function list(type: string): PMNode {
			return {
				type,
				attrs: { uid: "l" },
				content: [
					{
						type: "listItem",
						attrs: { uid: "i" },
						content: [
							textParagraph(
								"p",
								"one",
							),
						],
					},
				],
			}
		}

		const { element, before, after } = patched(
			callout("lucide:zap", list("bulletList")),
			callout("lucide:zap", list("orderedList")),
		)

		expect.soft(after[0]).not.toBe(before[0])
		expect.soft(fromXmlElement(element)).toEqual(
			fromXmlElement(
				attached(
					callout(
						"lucide:zap",
						list("orderedList"),
					),
				),
			),
		)
	})

	it("changes only the attributes that differ", ({ expect }) => {
		const { element, before, after } = patched(
			callout("lucide:zap", textParagraph("a", "one")),
			callout("lucide:flame", textParagraph("a", "one")),
		)

		expect.soft(after[0]).toBe(before[0])
		expect.soft(element.getAttribute("icon")).toBe("lucide:flame")
	})

	it("removes an attribute set to null", ({ expect }) => {
		const table = (align: string | null): PMNode => ({
			type: "table",
			attrs: { uid: "t" },
			content: [
				{
					type: "tableRow",
					attrs: { uid: "r" },
					content: [
						{
							type: "tableCell",
							attrs: {
								uid: "x",
								align,
							},
							content: [
								textParagraph(
									"p",
									"one",
								),
							],
						},
					],
				},
			],
		})

		const { element } = patched(table("center"), table(null))
		const row = element.get(0) as Y.XmlElement

		expect((row.get(0) as Y.XmlElement).getAttribute("align")).toBe(
			undefined,
		)
	})

	it("diffs the text of a textblock in place", ({ expect }) => {
		const { element, before, after } = patched(
			textParagraph("a", "one"),
			textParagraph("a", "one two"),
		)

		expect.soft(after[0]).toBe(before[0])
		expect.soft(element.toJSON()).toContain(">one two<")
	})

	it("leaves an element that already matches untouched", ({ expect }) => {
		const element = attached(
			callout("lucide:zap", textParagraph("a", "one")),
		)
		const updates: Uint8Array[] = []
		element.doc?.on("update", (update: Uint8Array) =>
			updates.push(update),
		)

		patchElement(
			element,
			fromXmlElement(element),
			fromXmlElement(element),
		)

		expect(updates).toEqual([])
	})
})
