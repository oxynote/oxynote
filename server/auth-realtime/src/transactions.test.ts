import { describe, it } from "vitest"
import * as Y from "yjs"
import { classifyChange, type Change } from "./transactions.js"
import { replaceYdocContent } from "./ydocument.js"

// comment mark keys as y-tiptap writes them: the mark name plus an
// eight-character hash of its attributes.
const COMMENT = "comment--Q29tbWVu"
const OTHER_COMMENT = "comment--T3RoZXIx"
const PENDING_COMMENT = "comment--UGVuZGlu"

type Marks = Record<string, unknown>

// Fixture is a server document and a client holding the same state. The
// client makes changes, and the server receives each as a remote update.
interface Fixture {
	server: Y.Doc
	client: Y.Doc
}

const NOTHING: Change = { content: false, title: false, icon: false }
const CONTENT: Change = { content: true, title: false, icon: false }

const PLAIN = [{ type: "text", text: "Restart the service now" }]

const BOLD_MIDDLE = [
	{ type: "text", text: "Restart " },
	{ type: "text", text: "the service", marks: [{ type: "bold" }] },
	{ type: "text", text: " now" },
]

// bold over the whole text, with an italic middle: written in one go, it
// holds bold boundaries on both sides of the italic run.
const BOLD_WITH_ITALIC_MIDDLE = [
	{ type: "text", text: "Restart ", marks: [{ type: "bold" }] },
	{
		type: "text",
		text: "the service",
		marks: [{ type: "bold" }, { type: "italic" }],
	},
	{ type: "text", text: " now", marks: [{ type: "bold" }] },
]

describe("classifyChange", () => {
	it.for([
		{
			name: "adding a comment changes nothing",
			input: (f: Fixture) =>
				sync(f, () => {
					mark(text(f.client), 8, 19, COMMENT, {
						commentId: "c1",
					})
				}),
			expected: NOTHING,
		},
		{
			name: "adding an overlapping comment changes nothing",
			input: (f: Fixture) => {
				sync(f, () => {
					mark(text(f.client), 0, 11, COMMENT, {
						commentId: "c1",
					})
				})

				return sync(f, () => {
					mark(
						text(f.client),
						8,
						19,
						OTHER_COMMENT,
						{
							commentId: "c2",
						},
					)
				})
			},
			expected: NOTHING,
		},
		{
			name: "resolving a comment changes nothing",
			input: (f: Fixture) => {
				sync(f, () => {
					mark(text(f.client), 8, 19, COMMENT, {
						commentId: "c1",
					})
				})

				return sync(f, () => {
					mark(
						text(f.client),
						8,
						19,
						COMMENT,
						null,
					)
				})
			},
			expected: NOTHING,
		},
		{
			name: "swapping a pending comment for the saved one changes nothing",
			input: (f: Fixture) => {
				sync(f, () => {
					mark(
						text(f.client),
						8,
						19,
						PENDING_COMMENT,
						{
							commentId: "pending-1",
						},
					)
				})

				return sync(f, () => {
					mark(
						text(f.client),
						8,
						19,
						PENDING_COMMENT,
						null,
					)
					mark(text(f.client), 8, 19, COMMENT, {
						commentId: "c1",
					})
				})
			},
			expected: NOTHING,
		},
		{
			name: "setting a block comment changes nothing",
			input: (f: Fixture) =>
				sync(f, () => {
					setAttribute(
						block(f.client),
						"nodeCommentId",
						"c1",
					)
				}),
			expected: NOTHING,
		},
		{
			name: "swapping a block comment changes nothing",
			input: (f: Fixture) => {
				sync(f, () => {
					setAttribute(
						block(f.client),
						"nodeCommentId",
						"pending-1",
					)
				})

				return sync(f, () => {
					setAttribute(
						block(f.client),
						"nodeCommentId",
						"c1",
					)
				})
			},
			expected: NOTHING,
		},
		{
			name: "removing a block comment changes nothing",
			input: (f: Fixture) => {
				sync(f, () => {
					setAttribute(
						block(f.client),
						"nodeCommentId",
						"c1",
					)
				})

				return sync(f, () => {
					block(f.client).removeAttribute(
						"nodeCommentId",
					)
				})
			},
			expected: NOTHING,
		},
		{
			name: "adding a paragraph changes the content",
			input: (f: Fixture) =>
				sync(f, () => {
					const paragraph = new Y.XmlElement(
						"paragraph",
					)

					paragraph.insert(0, [
						new Y.XmlText("Then check it"),
					])
					f.client
						.getXmlFragment("content")
						.insert(1, [paragraph])
				}),
			expected: CONTENT,
		},
		{
			name: "changing a block attribute changes the content",
			input: (f: Fixture) =>
				sync(f, () => {
					setAttribute(
						block(f.client),
						"textAlign",
						"center",
					)
				}),
			expected: CONTENT,
		},
		{
			name: "typing changes the content",
			input: (f: Fixture) =>
				sync(f, () => {
					text(f.client).insert(23, " please")
				}),
			expected: CONTENT,
		},
		{
			name: "typing at a comment's end changes the content",
			input: (f: Fixture) => {
				sync(f, () => {
					mark(text(f.client), 8, 19, COMMENT, {
						commentId: "c1",
					})
				})

				return sync(f, () => {
					text(f.client).insert(19, "s")
				})
			},
			expected: CONTENT,
		},
		{
			name: "deleting text changes the content",
			input: (f: Fixture) =>
				sync(f, () => {
					text(f.client).delete(19, 4)
				}),
			expected: CONTENT,
		},
		{
			name: "deleting commented text changes the content",
			input: (f: Fixture) => {
				sync(f, () => {
					mark(text(f.client), 8, 19, COMMENT, {
						commentId: "c1",
					})
				})

				return sync(f, () => {
					text(f.client).delete(8, 11)
				})
			},
			expected: CONTENT,
		},
		{
			name: "making text bold changes the content",
			input: (f: Fixture) =>
				sync(f, () => {
					mark(text(f.client), 0, 7, "bold", {})
				}),
			expected: CONTENT,
		},
		{
			name: "typing and commenting in one change changes the content",
			input: (f: Fixture) =>
				sync(f, () => {
					text(f.client).insert(23, " please")
					mark(text(f.client), 8, 19, COMMENT, {
						commentId: "c1",
					})
				}),
			expected: CONTENT,
		},
		{
			name: "editing the title changes the title",
			input: (f: Fixture) =>
				sync(f, () => {
					title(f.client).insert(7, " v2")
				}),
			expected: { content: false, title: true, icon: false },
		},
		{
			name: "changing the icon changes the icon",
			input: (f: Fixture) =>
				sync(f, () => {
					const icon = f.client.getText("icon")

					icon.delete(0, icon.length)
					icon.insert(0, "lucide:book")
				}),
			expected: { content: false, title: false, icon: true },
		},
		{
			name: "a comment added and removed while offline changes nothing",
			input: (f: Fixture) =>
				syncOffline(f, [
					() => {
						mark(
							text(f.client),
							8,
							19,
							PENDING_COMMENT,
							{
								commentId: "pending-1",
							},
						)
					},
					() => {
						mark(
							text(f.client),
							8,
							19,
							PENDING_COMMENT,
							null,
						)
					},
				]),
			expected: NOTHING,
		},
		{
			name: "a comment and typing made while offline change the content",
			input: (f: Fixture) =>
				syncOffline(f, [
					() => {
						mark(
							text(f.client),
							8,
							19,
							COMMENT,
							{ commentId: "c1" },
						)
					},
					() => {
						text(f.client).insert(
							23,
							" please",
						)
					},
				]),
			expected: CONTENT,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(input(fixture(PLAIN))).toEqual(expected)
	})

	describe("when the paragraph has bold in the middle", () => {
		it.for([
			{
				name: "a comment that rewrites bold with the editor's attributes changes nothing",
				input: (f: Fixture) =>
					sync(f, () => {
						mark(
							text(f.client),
							8,
							19,
							"bold",
							{
								nodeCommentId:
									null,
							},
						)
						mark(
							text(f.client),
							8,
							19,
							COMMENT,
							{
								commentId: "c1",
							},
						)
					}),
				expected: NOTHING,
			},
			{
				name: "a comment across bold text changes nothing",
				input: (f: Fixture) =>
					sync(f, () => {
						mark(
							text(f.client),
							4,
							15,
							COMMENT,
							{
								commentId: "c1",
							},
						)
					}),
				expected: NOTHING,
			},
			{
				name: "removing bold changes the content",
				input: (f: Fixture) =>
					sync(f, () => {
						mark(
							text(f.client),
							8,
							19,
							"bold",
							null,
						)
					}),
				expected: CONTENT,
			},
		])("$name", ({ input, expected }, { expect }) => {
			expect(input(fixture(BOLD_MIDDLE))).toEqual(expected)
		})
	})

	describe("when the paragraph was written in one go", () => {
		it.for([
			{
				name: "a comment that rewrites other marks' boundaries changes nothing",
				input: (f: Fixture) =>
					sync(f, () => {
						mark(
							text(f.client),
							19,
							23,
							COMMENT,
							{
								commentId: "c1",
							},
						)
					}),
				expected: NOTHING,
			},
			{
				name: "resolving a comment in a paragraph written in one go changes nothing",
				input: (f: Fixture) => {
					sync(f, () => {
						mark(
							text(f.client),
							19,
							23,
							COMMENT,
							{
								commentId: "c1",
							},
						)
					})

					return sync(f, () => {
						mark(
							text(f.client),
							19,
							23,
							COMMENT,
							null,
						)
					})
				},
				expected: NOTHING,
			},
		])("$name", ({ input, expected }, { expect }) => {
			expect(input(fixture(BOLD_WITH_ITALIC_MIDDLE))).toEqual(
				expected,
			)
		})
	})
})

// fixture seeds a server document with one paragraph holding the given
// text nodes, and gives a client the same state.
function fixture(content: unknown[]): Fixture {
	const server = new Y.Doc()

	replaceYdocContent(server, {
		name: "Runbook",
		content: {
			type: "doc",
			content: [
				{
					type: "paragraph",
					attrs: { uid: "p1" },
					content,
				},
			],
		},
		icon: "lucide:file",
	})

	const client = new Y.Doc()
	Y.applyUpdate(client, Y.encodeStateAsUpdate(server))

	return { server, client }
}

// sync makes the change on the client and hands it to the server as one
// remote update.
function sync(f: Fixture, change: () => void): Change {
	return syncOffline(f, [change])
}

// syncOffline makes each change on the client in its own transaction,
// then hands them to the server as one update, the way a client that
// reconnects sends what the server missed.
function syncOffline(f: Fixture, changes: (() => void)[]): Change {
	const known = Y.encodeStateVector(f.server)

	for (const change of changes) {
		f.client.transact(change)
	}

	// Hocuspocus applies each message under an origin of its own.
	const origin = { source: "connection" }
	let result: Change | undefined

	const listener = (tr: Y.Transaction) => {
		if (tr.origin === origin) {
			result = classifyChange(tr)
		}
	}

	f.server.on("afterTransaction", listener)
	Y.applyUpdate(f.server, Y.encodeStateAsUpdate(f.client, known), origin)
	f.server.off("afterTransaction", listener)

	if (!result) {
		throw new Error("the server applied no transaction")
	}

	return result
}

function block(doc: Y.Doc): Y.XmlElement {
	return doc.getXmlFragment("content").get(0) as Y.XmlElement
}

function text(doc: Y.Doc): Y.XmlText {
	return block(doc).get(0) as Y.XmlText
}

function title(doc: Y.Doc): Y.XmlText {
	return (doc.getXmlFragment("name").get(0) as Y.XmlElement).get(
		0,
	) as Y.XmlText
}

// setAttribute sets a block attribute to a value that is not a string,
// as y-tiptap does for node attributes.
function setAttribute(element: Y.XmlElement, key: string, value: unknown) {
	;(
		element as unknown as {
			setAttribute(key: string, value: unknown): void
		}
	).setAttribute(key, value)
}

// mark sets or, with null, removes one mark on a range, then writes the
// whole paragraph's marks the way y-tiptap does: it retains every run
// with all its marks, and sets each mark key the text holds to null where
// the run lacks it.
function mark(
	ytext: Y.XmlText,
	from: number,
	to: number,
	key: string,
	value: unknown,
) {
	const chars: Marks[] = []

	for (const op of ytext.toDelta() as {
		insert: string
		attributes?: Marks
	}[]) {
		chars.push(
			...Array.from(op.insert, () => ({ ...op.attributes })),
		)
	}

	const keys: Marks = {}

	for (let n = ytext._start; n; n = n.right) {
		if (!n.deleted && n.content instanceof Y.ContentFormat) {
			keys[n.content.key] = null
		}
	}

	const runs: { retain: number; attributes: Marks }[] = []

	chars.forEach((attributes, i) => {
		const inRange = i >= from && i < to
		const next = Object.fromEntries(
			Object.entries(attributes).filter(
				([name]) => !inRange || name !== key,
			),
		)

		if (inRange && value !== null) {
			next[key] = value
		}

		const last = runs.at(-1)

		if (
			last &&
			JSON.stringify(last.attributes) === JSON.stringify(next)
		) {
			last.retain++
		} else {
			runs.push({ retain: 1, attributes: next })
		}
	})

	ytext.applyDelta(
		runs.map((run) => ({
			retain: run.retain,
			attributes: { ...keys, ...run.attributes },
		})),
	)
}
