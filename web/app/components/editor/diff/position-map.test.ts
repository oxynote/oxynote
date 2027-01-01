import { Schema, type Node as PMNode } from "@tiptap/pm/model"
import { describe, expect, it } from "vitest"
import {
	buildPositionMap,
	buildPositionMapFromDoc,
	DiffStatus,
	segmentTextByDiffStatus,
} from "./position-map"
import { doc, paragraph } from "../test-helpers"

// minimal schema for the live-document variants: block attrs mirror the
// ones computeMergedDocument stamps, marks mirror the inline diff marks
const schema = new Schema({
	nodes: {
		doc: { content: "block*" },
		paragraph: {
			group: "block",
			content: "inline*",
			attrs: {
				diffStatus: { default: null },
				modifiedIndex: { default: null },
				originalIndex: { default: null },
				uid: { default: null },
			},
		},
		wrapper: {
			group: "block",
			content: "block+",
			attrs: { diffStatus: { default: null } },
		},
		text: { group: "inline" },
	},
	marks: {
		bold: {},
		diffTextAdded: {},
		diffTextRemoved: {},
	},
})

function pmParagraph(
	attrs: Record<string, unknown> | null,
	...content: PMNode[]
): PMNode {
	return schema.nodes.paragraph.create(attrs, content)
}

function pmWrapper(
	attrs: Record<string, unknown> | null,
	...content: PMNode[]
): PMNode {
	return schema.nodes.wrapper.create(attrs, content)
}

function pmDoc(...content: PMNode[]): PMNode {
	return schema.nodes.doc.create(null, content)
}

describe("buildPositionMap", () => {
	it("returns no entries for an empty document", () => {
		expect(buildPositionMap({ type: "doc" })).toEqual([])
	})

	it("accumulates positions from estimated node sizes", () => {
		// sizes: "ab" -> 2 + 2 = 4, "" -> 2, nested paragraph -> 2 + (2 + 2) = 6
		const map = buildPositionMap(
			doc(paragraph("ab"), paragraph(""), {
				type: "blockquote",
				content: [paragraph("cd")],
			}),
		)

		expect(map.map((e) => [e.startPos, e.nodeSize])).toEqual([
			[0, 4],
			[4, 2],
			[6, 6],
		])
	})

	it("defaults attribute-less blocks to unchanged modified blocks", () => {
		const [entry] = buildPositionMap(doc(paragraph("ab")))

		expect(entry).toEqual({
			source: "modified",
			blockIndex: 0,
			startPos: 0,
			nodeSize: 4,
			diffStatus: DiffStatus.Unchanged,
			uid: null,
		})
	})

	it.for([
		{
			name: "maps a removed block to its original index",
			attrs: {
				diffStatus: DiffStatus.Removed,
				originalIndex: 3,
				modifiedIndex: null,
				uid: "u1",
			},
			expected: {
				source: "original",
				blockIndex: 3,
				diffStatus: DiffStatus.Removed,
				uid: "u1",
			},
		},
		{
			name: "maps an added block to its modified index",
			attrs: {
				diffStatus: DiffStatus.Added,
				originalIndex: null,
				modifiedIndex: 2,
				uid: "u2",
			},
			expected: {
				source: "modified",
				blockIndex: 2,
				diffStatus: DiffStatus.Added,
				uid: "u2",
			},
		},
		{
			name: "maps a modified block to its modified index",
			attrs: {
				diffStatus: DiffStatus.Modified,
				originalIndex: 1,
				modifiedIndex: 4,
				uid: "u3",
			},
			expected: {
				source: "modified",
				blockIndex: 4,
				diffStatus: DiffStatus.Modified,
				uid: "u3",
			},
		},
	])("$name", ({ attrs, expected }, { expect }) => {
		const [entry] = buildPositionMap(doc(paragraph("ab", attrs)))

		expect(entry).toMatchObject(expected)
	})
})

describe("buildPositionMapFromDoc", () => {
	it("returns no entries for an empty document", () => {
		expect(buildPositionMapFromDoc(pmDoc())).toEqual([])
	})

	it("records real node positions and sizes", () => {
		const map = buildPositionMapFromDoc(
			pmDoc(pmParagraph(null, schema.text("ab")), pmParagraph(null)),
		)

		expect(map.map((e) => [e.startPos, e.nodeSize])).toEqual([
			[0, 4],
			[4, 2],
		])
	})

	it("defaults attribute-less blocks to unchanged modified blocks", () => {
		const [entry] = buildPositionMapFromDoc(
			pmDoc(pmParagraph(null, schema.text("ab"))),
		)

		expect(entry).toEqual({
			source: "modified",
			blockIndex: 0,
			startPos: 0,
			nodeSize: 4,
			diffStatus: DiffStatus.Unchanged,
			uid: null,
		})
	})

	it.for([
		{
			name: "maps a removed block to its original index",
			attrs: {
				diffStatus: DiffStatus.Removed,
				originalIndex: 3,
				modifiedIndex: null,
				uid: "u1",
			},
			expected: {
				source: "original",
				blockIndex: 3,
				diffStatus: DiffStatus.Removed,
				uid: "u1",
			},
		},
		{
			name: "maps an added block to its modified index",
			attrs: {
				diffStatus: DiffStatus.Added,
				originalIndex: null,
				modifiedIndex: 2,
				uid: "u2",
			},
			expected: {
				source: "modified",
				blockIndex: 2,
				diffStatus: DiffStatus.Added,
				uid: "u2",
			},
		},
		{
			name: "maps a modified block to its modified index",
			attrs: {
				diffStatus: DiffStatus.Modified,
				originalIndex: 1,
				modifiedIndex: 4,
				uid: "u3",
			},
			expected: {
				source: "modified",
				blockIndex: 4,
				diffStatus: DiffStatus.Modified,
				uid: "u3",
			},
		},
	])("$name", ({ attrs, expected }, { expect }) => {
		const [entry] = buildPositionMapFromDoc(
			pmDoc(pmParagraph(attrs, schema.text("ab"))),
		)

		expect(entry).toMatchObject(expected)
	})
})

describe("segmentTextByDiffStatus", () => {
	const removedMark = schema.marks.diffTextRemoved.create()
	const addedMark = schema.marks.diffTextAdded.create()

	it("splits a modified block at its inline diff marks", () => {
		const document = pmDoc(
			pmParagraph(
				{ diffStatus: DiffStatus.Modified },
				schema.text("keep"),
				schema.text("old", [removedMark]),
				schema.text("new", [addedMark]),
			),
		)

		expect(shape(document)).toEqual([
			[DiffStatus.Unchanged, "keep"],
			[DiffStatus.Removed, "old"],
			[DiffStatus.Added, "new"],
		])
	})

	it("reads the marks of a block inside a wrapper without a status", () => {
		const document = pmDoc(
			pmWrapper(
				null,
				pmWrapper(
					{ diffStatus: DiffStatus.Modified },
					pmParagraph(
						{ diffStatus: DiffStatus.Modified },
						schema.text("keep"),
						schema.text("old", [removedMark]),
					),
				),
			),
		)

		expect(shape(document)).toEqual([
			[DiffStatus.Unchanged, "keep"],
			[DiffStatus.Removed, "old"],
		])
	})

	it.for([DiffStatus.Removed, DiffStatus.Added])(
		"gives the text of a nested %s block the status of that block",
		(status, { expect }) => {
			const document = pmDoc(
				pmWrapper(
					{ diffStatus: DiffStatus.Modified },
					pmParagraph(
						{ diffStatus: DiffStatus.Unchanged },
						schema.text("kept"),
					),
					pmWrapper(
						{ diffStatus: status },
						pmParagraph(null, schema.text("part")),
					),
				),
			)

			expect(shape(document)).toEqual([
				[DiffStatus.Unchanged, "kept"],
				[status, "part"],
			])
		},
	)

	it("joins text that only a formatting mark splits", () => {
		const document = pmDoc(
			pmParagraph(
				{ diffStatus: DiffStatus.Removed },
				schema.text("plain "),
				schema.text("bold", [schema.marks.bold.create()]),
			),
		)

		expect(shape(document)).toEqual([[DiffStatus.Removed, "plain bold"]])
	})

	it("cuts the segments to the range and names their block", () => {
		// the paragraphs open at 0 and 7
		const document = pmDoc(
			pmParagraph(null, schema.text("first")),
			pmParagraph(null, schema.text("second")),
		)

		expect(segmentTextByDiffStatus(document, 3, 11)).toEqual([
			{
				status: DiffStatus.Unchanged,
				from: 3,
				to: 6,
				block: document.child(0),
				blockPos: 0,
			},
			{
				status: DiffStatus.Unchanged,
				from: 8,
				to: 11,
				block: document.child(1),
				blockPos: 7,
			},
		])
	})

	it("returns no segments for a range without text", () => {
		const document = pmDoc(pmParagraph(null), pmParagraph(null))

		expect(segmentTextByDiffStatus(document, 0, 4)).toEqual([])
	})
})

// the status and text of every segment of a whole document
function shape(document: PMNode): [DiffStatus, string][] {
	return segmentTextByDiffStatus(document, 0, document.content.size).map(
		({ status, from, to }) => [status, document.textBetween(from, to)],
	)
}
