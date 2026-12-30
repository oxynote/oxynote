import { operatorKeywords, parser } from "@oxynote/lezer-lucene"
import { LanguageSupport, LRLanguage } from "@codemirror/language"
import {
	insertCompletionText,
	pickedCompletion,
	startCompletion,
	type Completion,
	type CompletionContext,
	type CompletionResult,
} from "@codemirror/autocomplete"
import type { SyntaxNode } from "@lezer/common"
import { resolveTimeRange, TimeRangePreset } from "~/utils/time-range"
import type { VariableTreeResponse } from "~/utils"
import {
	TYPED_VARIABLE_PATTERN,
	variableCompletions,
} from "./variable-completion"

const luceneLanguage = LRLanguage.define({
	name: "lucene",
	parser,
})

const INFO_KEY = "query-languages.opensearch"

// the field whose value is the name of another field. It matches the logs
// that have that field.
const EXISTS_FIELD = "_exists_"

// the word that separates the bounds of a range
const RANGE_TO = "TO"

// the text a field name or a value is typed in. Lucene ends a word at
// white space and at the characters it reads as syntax, unless a backslash
// escapes them. A +, - or ! in front of a word is an operator, so the
// word starts after it.
const WORD_BEFORE_CURSOR =
	/(?:\\[\s\S]|[^\s()[\]{}":^~\\+\-!])(?:\\[\s\S]|[^\s()[\]{}":^~\\])*$/
const WORD_CHARS = /^(?:\\[\s\S]|[^\s()[\]{}":^~\\])*$/
const WORD_CHAR = /[^\s()[\]{}":^~\\]/

// a value that needs no quotes. Lucene would read web-0 or 東京 as one term
// too, but on a text field the cluster splits it and matches either part.
const BARE_VALUE = /^[A-Za-z0-9_]+$/

// the characters Lucene reads as syntax in a term. A backslash before one
// makes Lucene read it as text.
const LUCENE_SPECIAL = /[\s+\-&|!(){}[\]^"~*?:\\/<>=]/g

// the words Lucene reads as operators, which a bare value cannot be
const OPERATOR_WORDS = new Set([...operatorKeywords, RANGE_TO])

// openPhrase finds the phrase the cursor is in, from the text before it.
// The parse tree cannot say this alone, because an unclosed phrase has no
// node, but a value is typed in an unclosed phrase.
function openPhrase(text: string): number | null {
	let from: number | null = null

	for (let i = 0; i < text.length; i++) {
		const c = text.charAt(i)

		if (c === "\\") {
			i++
		} else if (c === '"') {
			from = from === null ? i : null
		}
	}

	return from
}

// phraseEnd finds where the phrase around pos closes. It gives pos when
// the phrase is still open.
function phraseEnd(doc: string, pos: number) {
	for (let i = pos; i < doc.length; i++) {
		if (doc.charAt(i) === "\\") {
			i++
		} else if (doc.charAt(i) === '"') {
			return i + 1
		}
	}

	return pos
}

// probe parses the query with word in place of the text between from and
// to, and gives the node the word became. It gives null when the grammar
// refuses the word there. The parser recovers from such an error by
// inventing tokens, so the node alone does not show it. The tail is text
// that a word needs after it, such as the : after a field name.
function probe(doc: string, from: number, to: number, word: string, tail = "") {
	const text = doc.slice(0, from) + word + tail + doc.slice(to)
	const tree = parser.parse(text)
	const end = from + word.length
	const cursor = tree.cursor()

	do {
		if (cursor.type.isError && cursor.from >= from && cursor.from < end) {
			return null
		}
	} while (cursor.next())

	return { text, node: tree.resolveInner(from, 1) }
}

// valueField names the field whose values fit where the probed variable
// stands. That is the field of the closest field query, when the variable
// is its value or a term of a group that is its value. Null in a range, a
// comparison, a field name, outside any field query, and for a field name
// that is a variable or the * of every field.
function valueField(node: SyntaxNode, text: string): string | null {
	if (node.name !== "VariableReference") {
		return null
	}

	let holder = node.parent

	while (holder?.name === "Group") {
		holder = holder.parent
	}

	const name = holder?.name === "FieldQuery" && holder.getChild("FieldName")
	const field = name && !name.firstChild && text.slice(name.from, name.to)

	return field && field !== "*" ? unescape(field) : null
}

// unescape reads a field name as Lucene does, without the backslashes
// that make it read a character as text
function unescape(name: string): string {
	return name.replace(/\\(.)/gsu, "$1")
}

// escapeName writes a field name as Lucene reads it, so a name such as
// http.status-code stays one field
function escapeName(name: string): string {
	return name.replace(LUCENE_SPECIAL, "\\$&")
}

// quoteValue writes a value as a term when it is a plain word, and as a
// phrase otherwise
function quoteValue(value: string): string {
	return BARE_VALUE.test(value) && !OPERATOR_WORDS.has(value)
		? value
		: `"${escapePhrase(value)}"`
}

// escapePhrase writes a value as the inside of a phrase
function escapePhrase(value: string): string {
	return value.replace(/[\\"]/g, "\\$&")
}

// replaceUpTo gives a completion that also replaces the text between the
// cursor and end. A plain completion ends at the cursor, so it leaves the
// rest of a value in place.
function replaceUpTo(text: string, end: number): Completion["apply"] {
	return (view, completion, from) => {
		view.dispatch({
			...insertCompletionText(view.state, text, from, end),
			annotations: pickedCompletion.of(completion),
		})
	}
}

// applyAndContinue gives a completion that opens the menu again after it,
// so a field name and its : are followed by the field's values
function applyAndContinue(text: string): Completion["apply"] {
	return (view, completion, from, to) => {
		view.dispatch({
			...insertCompletionText(view.state, text, from, to),
			annotations: pickedCompletion.of(completion),
		})
		startCompletion(view)
	}
}

// variableSlot is where a variable would go at the cursor: over the $key
// typed so far, or at the cursor before anything is typed. Null when the
// cursor is in the middle of another word or no variable fits there. Any
// text fits in a phrase, so a variable does too.
function variableSlot(ctx: CompletionContext, inPhrase: boolean) {
	const typed = ctx.matchBefore(TYPED_VARIABLE_PATTERN)
	if (!typed && ctx.matchBefore(/\w+$/)) {
		return null
	}

	const from = typed?.from ?? ctx.pos
	const doc = ctx.state.doc.toString()
	const fits =
		inPhrase ||
		probe(doc, from, ctx.pos, "$x")?.node.name === "VariableReference"

	return fits ? { from: from, typed: !!typed } : null
}

export function useLuceneQueryExtension(
	t: (key: string) => string,
	dataSourceId: MaybeRefOrGetter<string | null | undefined>,
	timeRange: MaybeRefOrGetter<TimeRangePreset | null | undefined>,
	enable: MaybeRefOrGetter<boolean>,
	variables: MaybeRefOrGetter<VariableTreeResponse>,
) {
	const { useLogFields, useLogFieldValues } = useLogDataSourceAPI()

	const fieldsParams = ref<LogFieldsParams | null>(null)
	const fetchFields = useLogFields(dataSourceId, fieldsParams, enable)

	const fieldValuesParams = ref<LogFieldValuesParams | null>(null)
	const fetchFieldValues = useLogFieldValues(
		dataSourceId,
		fieldValuesParams,
		enable,
	)

	// a lookup reads the block's time range. OpenSearch lists the fields of
	// its mapping whatever the query, so the values are not narrowed by
	// the rest of the query either.
	function lookupParams() {
		const preset = toValue(timeRange) || TimeRangePreset.Last5Minutes
		const { from, to } = resolveTimeRange(preset)

		return { from: from, to: to, timeRangeKey: preset }
	}

	async function fieldNames(suffix: string): Promise<Completion[]> {
		fieldsParams.value = lookupParams()
		const res = await fetchFields.refresh()

		// the menu matches the typed text against the label, and that text
		// is the escaped name
		return (res.data?.fields ?? []).map((field) => ({
			label: escapeName(field.name),
			displayLabel: field.name,
			apply: suffix
				? applyAndContinue(`${escapeName(field.name)}${suffix}`)
				: escapeName(field.name),
			type: "property",
			info: t(`${INFO_KEY}.field`),
		}))
	}

	async function fieldValues(
		field: string,
		apply: (value: string) => Completion["apply"],
	): Promise<Completion[]> {
		fieldValuesParams.value = { ...lookupParams(), field: field }
		const res = await fetchFieldValues.refresh()

		return (res.data?.values ?? []).map(({ value }) => ({
			label: value,
			apply: apply(value),
			type: "text",
		}))
	}

	function keywordCompletions(words: string[]): Completion[] {
		return words.map((word) => ({
			label: word,
			type: "keyword",
			info: t(`${INFO_KEY}.keywords.${word.toLowerCase()}`),
		}))
	}

	async function phraseCompletions(
		ctx: CompletionContext,
		from: number,
	): Promise<CompletionResult | null> {
		const doc = ctx.state.doc.toString()
		const end = phraseEnd(doc, ctx.pos)
		const probed = probe(doc, from, end, "$x")
		const field = probed && valueField(probed.node, probed.text)

		if (!field || field === EXISTS_FIELD) {
			return null
		}

		// the phrase's text ends before its closing quote, or at the cursor
		// while the phrase is still open
		const textEnd = end > ctx.pos ? end - 1 : ctx.pos

		return {
			from: from + 1,
			options: await fieldValues(field, (value) => {
				const text = escapePhrase(value)

				return textEnd > ctx.pos ? replaceUpTo(text, textEnd) : text
			}),
		}
	}

	// wordCompletions offers what the grammar takes at the cursor. It asks
	// by probing one word of each kind, because every word of a kind is
	// valid in the same places.
	async function wordCompletions(
		ctx: CompletionContext,
	): Promise<CompletionResult | null> {
		const doc = ctx.state.doc.toString()
		if (WORD_CHAR.test(doc.charAt(ctx.pos))) {
			return null
		}

		const from = ctx.matchBefore(WORD_BEFORE_CURSOR)?.from ?? ctx.pos
		const at = (word: string, tail = "") =>
			probe(doc, from, ctx.pos, word, tail)
		const result = (options: Completion[]) => ({
			from: from,
			options: options,
			validFor: WORD_CHARS,
		})

		const variable = at("$x")
		const field = variable && valueField(variable.node, variable.text)

		if (field === EXISTS_FIELD) {
			return result(await fieldNames(""))
		}

		if (field) {
			return result(await fieldValues(field, quoteValue))
		}

		// the menu opens on its own once a word is typed. A menu at every
		// space would get in the way.
		if (!ctx.explicit && from === ctx.pos) {
			return null
		}

		const options: Completion[] = []
		const name = at("x", ":")
		// a field name typed in front of its : keeps that :
		const colon = doc.charAt(ctx.pos) === ":" ? "" : ":"

		if (name?.node.name === "FieldName") {
			options.push(...(await fieldNames(colon)), {
				label: EXISTS_FIELD,
				apply: colon
					? applyAndContinue(`${EXISTS_FIELD}${colon}`)
					: EXISTS_FIELD,
				type: "constant",
				info: t(`${INFO_KEY}.exists`),
			})
		}

		if (at("AND")?.node.name === "And") {
			options.push(...keywordCompletions(["AND", "OR"]))
		}

		if (at("NOT")?.node.name === "Not") {
			options.push(...keywordCompletions(["NOT"]))
		}

		if (at(RANGE_TO)?.node.name === "To") {
			options.push(...keywordCompletions([RANGE_TO]))
		}

		return options.length ? result(options) : null
	}

	async function complete(
		ctx: CompletionContext,
	): Promise<CompletionResult | null> {
		const phrase = openPhrase(ctx.state.sliceDoc(0, ctx.pos))
		const slot = variableSlot(ctx, phrase !== null)
		const variableOptions = slot
			? variableCompletions(toValue(variables), t)
			: []

		// a typed $key only ever matches a variable
		if (slot?.typed) {
			return {
				from: slot.from,
				options: variableOptions,
				validFor: TYPED_VARIABLE_PATTERN,
			}
		}

		if (ctx.matchBefore(TYPED_VARIABLE_PATTERN)) {
			return null
		}

		const res =
			phrase !== null
				? await phraseCompletions(ctx, phrase)
				: await wordCompletions(ctx)

		if (!res) {
			return slot && ctx.explicit
				? { from: slot.from, options: variableOptions }
				: null
		}

		return { ...res, options: [...res.options, ...variableOptions] }
	}

	return {
		extensions: computed(() => [
			new LanguageSupport(luceneLanguage, [
				luceneLanguage.data.of({ autocomplete: complete }),
			]),
		]),
	}
}
