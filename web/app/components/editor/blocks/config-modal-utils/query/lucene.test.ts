import { describe, it, vi } from "vitest"
import {
	EditorState,
	StateEffect,
	type Extension,
	type TransactionSpec,
} from "@codemirror/state"
import type { EditorView } from "@codemirror/view"
import {
	autocompletion,
	CompletionContext,
	completionStatus,
	type Completion,
	type CompletionSource,
} from "@codemirror/autocomplete"
import { syntaxTree } from "@codemirror/language"
import { highlightTree, tagHighlighter, tags } from "@lezer/highlight"
import queryLanguagesLocale from "../../../../../../i18n/locales/en/query-languages.json"
import { TimeRangePreset } from "~/utils/time-range"
import {
	installAutoImportGlobals,
	interpolatingT,
	stubLogAPI,
	variableTree,
	type LogStubData,
} from "./test-helpers"
import { useLuceneQueryExtension } from "./lucene"

installAutoImportGlobals()

const logAPIMock = vi.hoisted(() => vi.fn())

vi.mock("~/composables/api/useLogDataSourceAPI", () => ({
	default: logAPIMock,
}))

const DATA: LogStubData = {
	fields: {
		fields: [
			{ name: "level", kind: LogFieldKind.Field },
			{ name: "http.status-code", kind: LogFieldKind.Field },
		],
	},
	fieldValues: {
		values: [
			{ value: "error", count: 3 },
			{ value: 'a b"c', count: 1 },
			{ value: "AND", count: 1 },
			{ value: "web-0", count: 1 },
			{ value: "東京", count: 1 },
		],
	},
}

const VARIABLES = ["$env", "$window"]
const INFO_KEY = "query-languages.opensearch"

describe("useLuceneQueryExtension", () => {
	describe("after a field", () => {
		it("offers the values of the field", async ({ expect }) => {
			const { complete, captured } = makeComplete()
			const { labels } = await complete("level:¦")

			expect(labels).toEqual([
				"error",
				'a b"c',
				"AND",
				"web-0",
				"東京",
				...VARIABLES,
			])
			expect(captured.fieldValuesParams?.value).toMatchObject({
				field: "level",
				timeRangeKey: TimeRangePreset.Last1Hour,
			})
		})

		it("reads the field by its unescaped name", async ({ expect }) => {
			const { complete, captured } = makeComplete()
			await complete(String.raw`http.status\-code:¦`)

			expect(captured.fieldValuesParams?.value?.field).toBe("http.status-code")
		})

		it("offers the values in a group after the field", async ({ expect }) => {
			const { complete, captured } = makeComplete()
			const { labels } = await complete("level:(warn OR ¦)")

			expect(labels).toContain("error")
			expect(captured.fieldValuesParams?.value?.field).toBe("level")
		})

		it.for([
			{ name: "a plain word as it is", value: "error", doc: "level:error" },
			{
				name: "any other value as a phrase",
				value: 'a b"c',
				doc: String.raw`level:"a b\"c"`,
			},
			{
				name: "an operator word as a phrase",
				value: "AND",
				doc: 'level:"AND"',
			},
			{
				name: "a value with a hyphen as a phrase",
				value: "web-0",
				doc: 'level:"web-0"',
			},
			{
				name: "a value in Japanese as a phrase",
				value: "東京",
				doc: 'level:"東京"',
			},
		])("writes $name", async ({ value, doc }, { expect }) => {
			const { complete } = makeComplete()
			const { options, from, state } = await complete("level:¦")

			expect(
				accept(
					state,
					options.find((o) => o.label === value),
					from,
				),
			).toBe(doc)
		})

		it("offers the field names after _exists_", async ({ expect }) => {
			const { complete, api } = makeComplete()
			const { labels, options } = await complete("_exists_:¦")

			expect(labels).toEqual(["level", "http.status-code", ...VARIABLES])
			expect(options[1]?.apply).toBe(String.raw`http.status\-code`)
			expect(api.fieldValues.refresh).not.toHaveBeenCalled()
		})

		it("offers no values in a range", async ({ expect }) => {
			const { complete, api } = makeComplete()
			const { labels } = await complete("status:[¦")

			expect(labels).not.toContain("error")
			expect(api.fieldValues.refresh).not.toHaveBeenCalled()
		})
	})

	describe("in a phrase", () => {
		it("offers the values of the phrase's field", async ({ expect }) => {
			const { complete } = makeComplete()
			const { labels, from } = await complete('level:"er¦')

			expect(labels).toEqual(["error", 'a b"c', "AND", "web-0", "東京"])
			expect(from).toBe(7)
		})

		it("escapes a value inside the phrase", async ({ expect }) => {
			const { complete } = makeComplete()
			const { options, from, state } = await complete('level:"¦"')

			expect(accept(state, options[1], from)).toBe(String.raw`level:"a b\"c"`)
		})

		it("replaces the rest of the phrase's text", async ({ expect }) => {
			const { complete } = makeComplete()
			const { options, from, state } = await complete('level:"e¦rr" AND x')

			expect(accept(state, options[0], from)).toBe('level:"error" AND x')
		})

		it("offers no values in a phrase without a field", async ({ expect }) => {
			const { complete, api } = makeComplete()
			const { labels } = await complete('"disk ¦', true)

			expect(labels).toEqual(VARIABLES)
			expect(api.fieldValues.refresh).not.toHaveBeenCalled()
		})
	})

	describe("on request", () => {
		it("offers the fields, _exists_ and NOT at the start", async ({
			expect,
		}) => {
			const { complete } = makeComplete()
			const { labels, options, from, state } = await complete("¦", true)

			expect(labels).toEqual([
				"level",
				"http.status-code",
				"_exists_",
				"NOT",
				...VARIABLES,
			])
			expect(accept(state, options[1], from)).toBe(
				String.raw`http.status\-code:`,
			)
		})

		it.for([
			{ label: "level", doc: "level:" },
			{ label: "_exists_", doc: "_exists_:" },
		])(
			"opens the menu again after $label is picked",
			async ({ label, doc }, { expect }) => {
				const { complete } = makeComplete()
				const { options, from, state } = await complete("¦", true)
				const option = options.find((o) => o.label === label)
				const view = {
					state: state.update({
						effects: StateEffect.appendConfig.of(autocompletion()),
					}).state,
					dispatch: (spec: TransactionSpec) => {
						view.state = view.state.update(spec).state
					},
				}

				if (typeof option?.apply !== "function" || from === null) {
					throw new Error(`${label} does not apply through a function`)
				}

				option.apply(view as unknown as EditorView, option, from, from)

				expect(view.state.doc.toString()).toBe(doc)
				expect(completionStatus(view.state)).toBe("pending")
			},
		)

		it("offers AND and OR after a clause", async ({ expect }) => {
			const { complete } = makeComplete()
			const { labels } = await complete("level:error ¦", true)

			expect(labels).toEqual(expect.arrayContaining(["AND", "OR", "NOT"]))
		})

		it("offers TO between the ends of a range", async ({ expect }) => {
			const { complete } = makeComplete()
			const { labels } = await complete("status:[400 ¦", true)

			expect(labels).toContain("TO")
		})

		it("offers the fields while a word is typed without a request", async ({
			expect,
		}) => {
			const { complete, api } = makeComplete()
			const { labels, from } = await complete("lev¦")

			expect(labels).toContain("level")
			expect(from).toBe(0)
			expect(api.fields.refresh).toHaveBeenCalledOnce()
		})

		it("offers nothing before a word is typed without a request", async ({
			expect,
		}) => {
			const { complete, api } = makeComplete()
			const { labels } = await complete("level:error ¦")

			expect(labels).toEqual([])
			expect(api.fields.refresh).not.toHaveBeenCalled()
		})
	})

	describe("while typing", () => {
		it.for(["-", "+", "!"])(
			"starts the field name after a %s operator",
			async (operator, { expect }) => {
				const { complete } = makeComplete()
				const { labels, from } = await complete(`${operator}lev¦`)

				expect(labels).toContain("level")
				expect(from).toBe(1)
			},
		)

		it("replaces the whole of an escaped field name", async ({ expect }) => {
			const { complete } = makeComplete()
			const { options, from, state } = await complete(
				String.raw`http.status\-co¦`,
			)

			expect(from).toBe(0)
			expect(
				accept(
					state,
					options.find((o) => o.displayLabel === "http.status-code"),
					from,
				),
			).toBe(String.raw`http.status\-code:`)
		})

		it("keeps the : that follows the field name", async ({ expect }) => {
			const { complete } = makeComplete()
			const { options, from, state } = await complete("lev¦:error")

			expect(
				accept(
					state,
					options.find((o) => o.label === "level"),
					from,
				),
			).toBe("level:error")
		})
	})

	describe("lookups", () => {
		it("offers no fields when the field lookup fails", async ({ expect }) => {
			const { complete, api } = makeComplete()
			api.fields.refresh.mockResolvedValue({ data: undefined })
			const { labels } = await complete("¦", true)

			expect(labels).toEqual(["_exists_", "NOT", ...VARIABLES])
		})

		it("offers no values when the value lookup fails", async ({ expect }) => {
			const { complete, api } = makeComplete()
			api.fieldValues.refresh.mockResolvedValue({ data: undefined })
			const { labels } = await complete("level:¦")

			expect(labels).toEqual(VARIABLES)
		})

		it("looks up the last 5 minutes when the block has no time range", async ({
			expect,
		}) => {
			const { complete, captured } = makeComplete(variableTree(), null)
			await complete("level:¦")

			expect(captured.fieldValuesParams?.value?.timeRangeKey).toBe(
				TimeRangePreset.Last5Minutes,
			)
		})
	})

	describe("variables", () => {
		it("offers only the variables once a $ is typed", async ({ expect }) => {
			const { complete, api } = makeComplete()
			const { labels, from } = await complete("level:$¦")

			expect(labels).toEqual(VARIABLES)
			expect(from).toBe(6)
			expect(api.fieldValues.refresh).not.toHaveBeenCalled()
		})

		it("offers the variables in a phrase", async ({ expect }) => {
			const { complete } = makeComplete()
			const { labels } = await complete('"$¦')

			expect(labels).toEqual(VARIABLES)
		})
	})

	it("offers nothing in the middle of a word", async ({ expect }) => {
		const { complete } = makeComplete()
		const { labels, from } = await complete("lev¦el", true)

		expect(labels).toEqual([])
		expect(from).toBeNull()
	})

	it.for([
		{ name: "a field", doc: "¦", label: "level", key: "field" },
		{ name: "_exists_", doc: "¦", label: "_exists_", key: "exists" },
		{ name: "NOT", doc: "¦", label: "NOT", key: "keywords.not" },
		{ name: "AND", doc: "a ¦", label: "AND", key: "keywords.and" },
		{ name: "OR", doc: "a ¦", label: "OR", key: "keywords.or" },
		{ name: "TO", doc: "x:[1 ¦", label: "TO", key: "keywords.to" },
	])("describes $name", async ({ doc, label, key }, { expect }) => {
		const { complete } = makeComplete()
		const { options } = await complete(doc, true)
		const info = options.find((o) => o.label === label)?.info

		expect(info).toBe(`${INFO_KEY}.${key}`)
		expect(localeText(info)).toBeDefined()
	})

	it("highlights the query with the grammar's tags", ({ expect }) => {
		const { extensions } = makeComplete()
		const state = EditorState.create({
			doc: 'level:"error" AND NOT x',
			extensions: extensions.value as Extension,
		})
		const classes: string[] = []
		const highlighter = tagHighlighter([
			{ tag: tags.propertyName, class: "field" },
			{ tag: tags.string, class: "string" },
			{ tag: tags.logicOperator, class: "operator" },
		])
		highlightTree(syntaxTree(state), highlighter, (_from, _to, cls) => {
			classes.push(cls)
		})

		expect(classes).toEqual(["field", "string", "operator", "operator"])
	})
})

// the English text of a description key
function localeText(key: Completion["info"]) {
	let node: unknown = queryLanguagesLocale

	for (const part of String(key).split(".")) {
		node = (node as Record<string, unknown>)[part]
	}

	return typeof node === "string" ? node : undefined
}

// accept picks a completion the way the editor does, and gives the doc
// that results
function accept(
	state: EditorState,
	option: Completion | undefined,
	from: number | null,
) {
	let doc = ""
	const view = {
		state: state,
		dispatch: (spec: TransactionSpec) => {
			doc = state.update(spec).state.doc.toString()
		},
	}

	if (!option || from === null) {
		return doc
	}

	if (typeof option.apply === "function") {
		option.apply(
			view as unknown as EditorView,
			option,
			from,
			state.selection.main.head,
		)
	} else {
		view.dispatch({
			changes: {
				from: from,
				to: state.selection.main.head,
				insert: option.apply ?? option.label,
			},
		})
	}

	return doc
}

function makeComplete(
	variables: VariableTreeResponse = variableTree(),
	timeRange: TimeRangePreset | null = TimeRangePreset.Last1Hour,
) {
	const stub = stubLogAPI(logAPIMock, DATA)
	const { extensions } = useLuceneQueryExtension(
		interpolatingT,
		() => "os-1",
		() => timeRange,
		() => true,
		() => variables,
	)

	// the cursor goes where the doc holds a ¦, which is removed
	async function complete(marked: string, explicit = false) {
		const pos = marked.indexOf("¦")
		const state = EditorState.create({
			doc: marked.replace("¦", ""),
			selection: { anchor: pos },
			extensions: extensions.value as Extension,
		})
		const sources = state.languageDataAt<CompletionSource>("autocomplete", pos)
		const ctx = new CompletionContext(state, pos, explicit)
		const options: Completion[] = []
		let from: number | null = null

		for (const source of sources) {
			const res = await source(ctx)

			if (res) {
				options.push(...res.options)
				from = res.from
			}
		}

		return {
			options,
			labels: options.map((o) => o.displayLabel ?? o.label),
			from,
			state,
		}
	}

	return { ...stub, extensions, complete }
}
