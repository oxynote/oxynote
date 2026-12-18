import { describe, it } from "vitest"
import { childBlocks, mergeBlock, uidOf } from "./merge.js"
import type { PMNode } from "./operations.js"
import { textParagraph } from "./test-helpers.js"

function blockquote(uid: string, ...children: PMNode[]): PMNode {
	return { type: "blockquote", attrs: { uid }, content: children }
}

describe("mergeBlock", () => {
	it.for([
		{
			name: "takes the live version of a node the writer left as in base",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("c", "two"),
				),
				live: blockquote(
					"b",
					textParagraph("a", "one!"),
					textParagraph("c", "two"),
				),
				ours: blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("c", "TWO"),
				),
			},
			expected: blockquote(
				"b",
				textParagraph("a", "one!"),
				textParagraph("c", "TWO"),
			),
		},
		{
			name: "keeps the writer's version where both changed a node",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
				),
				live: blockquote(
					"b",
					textParagraph("a", "person"),
				),
				ours: blockquote(
					"b",
					textParagraph("a", "writer"),
				),
			},
			expected: blockquote("b", textParagraph("a", "writer")),
		},
		{
			name: "keeps the writer's node whole where the person changed its type",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
				),
				live: textParagraph("b", "person"),
				ours: blockquote(
					"b",
					textParagraph("a", "writer"),
				),
			},
			expected: blockquote("b", textParagraph("a", "writer")),
		},
		{
			name: "keeps a child the person added after the child it follows",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("c", "two"),
				),
				live: blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("p", "new"),
					textParagraph("c", "two"),
				),
				ours: blockquote(
					"b",
					textParagraph("x", "first"),
					textParagraph("a", "one"),
					textParagraph("c", "two"),
				),
			},
			expected: blockquote(
				"b",
				textParagraph("x", "first"),
				textParagraph("a", "one"),
				textParagraph("p", "new"),
				textParagraph("c", "two"),
			),
		},
		{
			name: "puts a child the person added first when nothing precedes it",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
				),
				live: blockquote(
					"b",
					textParagraph("p", "new"),
					textParagraph("a", "one"),
				),
				ours: blockquote(
					"b",
					textParagraph("a", "ONE"),
				),
			},
			expected: blockquote(
				"b",
				textParagraph("p", "new"),
				textParagraph("a", "ONE"),
			),
		},
		{
			name: "drops a child the person deleted that the writer changed",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("c", "two"),
				),
				live: blockquote(
					"b",
					textParagraph("c", "two"),
				),
				ours: blockquote(
					"b",
					textParagraph("a", "ONE"),
					textParagraph("c", "two"),
				),
			},
			expected: blockquote("b", textParagraph("c", "two")),
		},
		{
			name: "drops a child the writer deleted that the person changed",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("c", "two"),
				),
				live: blockquote(
					"b",
					textParagraph("a", "one!"),
					textParagraph("c", "two"),
				),
				ours: blockquote(
					"b",
					textParagraph("c", "two"),
				),
			},
			expected: blockquote("b", textParagraph("c", "two")),
		},
		{
			name: "takes the live attributes when the writer changed only children",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
				),
				live: {
					...blockquote(
						"b",
						textParagraph("a", "one"),
					),
					attrs: { uid: "b", tone: "warm" },
				},
				ours: blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("n", "new"),
				),
			},
			expected: {
				...blockquote(
					"b",
					textParagraph("a", "one"),
					textParagraph("n", "new"),
				),
				attrs: { uid: "b", tone: "warm" },
			},
		},
		{
			name: "keeps the writer's attributes on a node it emptied",
			input: {
				base: blockquote(
					"b",
					textParagraph("a", "one"),
				),
				live: {
					...blockquote(
						"b",
						textParagraph("a", "one"),
					),
					attrs: { uid: "b", tone: "warm" },
				},
				ours: blockquote("b"),
			},
			expected: blockquote("b"),
		},
		{
			name: "gives children to a node the base holds without any",
			input: {
				base: blockquote("b"),
				live: blockquote("b"),
				ours: blockquote(
					"b",
					textParagraph("a", "one"),
				),
			},
			expected: blockquote("b", textParagraph("a", "one")),
		},
		{
			name: "keeps the writer's block when the base is another block",
			input: {
				base: blockquote(
					"other",
					textParagraph("a", "one"),
				),
				live: blockquote(
					"b",
					textParagraph("a", "one!"),
				),
				ours: blockquote(
					"b",
					textParagraph("a", "one"),
				),
			},
			expected: blockquote("b", textParagraph("a", "one")),
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(mergeBlock(input.base, input.live, input.ours)).toEqual(
			expected,
		)
	})

	it("refuses a block both sides moved to different places", ({
		expect,
	}) => {
		const x = textParagraph("x", "x")
		const base = blockquote(
			"r",
			blockquote("p1", x, textParagraph("a", "a")),
			blockquote("p2", textParagraph("b", "b")),
			blockquote("p3", textParagraph("c", "c")),
		)
		const live = blockquote(
			"r",
			blockquote("p1", textParagraph("a", "a")),
			blockquote("p2", textParagraph("b", "b"), x),
			blockquote("p3", textParagraph("c", "c")),
		)
		const ours = blockquote(
			"r",
			blockquote("p1", textParagraph("a", "a")),
			blockquote("p2", textParagraph("b", "b")),
			blockquote("p3", textParagraph("c", "c"), x),
		)

		expect(() => mergeBlock(base, live, ours)).toThrow(
			"someone else moved a block you moved while you wrote; call get_document for the branch, then send the write again",
		)
	})
})

describe("childBlocks", () => {
	it.for([
		{
			name: "returns children that all carry a uid",
			input: blockquote("b", textParagraph("a", "one")),
			expected: [textParagraph("a", "one")],
		},
		{
			name: "returns nothing for a node of text",
			input: textParagraph("a", "one"),
			expected: undefined,
		},
		{
			name: "returns nothing for a node without children",
			input: { type: "paragraph", attrs: { uid: "a" } },
			expected: undefined,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(childBlocks(input)).toEqual(expected)
	})
})

describe("uidOf", () => {
	it.for([
		{
			name: "returns the uid",
			input: textParagraph("a", "one"),
			expected: "a",
		},
		{
			name: "returns an empty string without one",
			input: { type: "text", text: "one" },
			expected: "",
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(uidOf(input)).toBe(expected)
	})
})
