import { LineFormat, type LogDialect, type LogFilter } from "./dialect"

// the keys that repeat a line's level, which its pill already shows
const LEVEL_KEYS = new Set(["level", "lvl", "detected_level"])

// the keys a structured line names its message with, in order of preference
const MESSAGE_KEYS = ["msg", "message", "log"]

// JSON number text: a sign, the whole part, a fraction and an exponent
const NUMBER = /^(-?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/

// JSON's source text API, which the TypeScript lib does not type yet. An
// older engine has no isRawJSON and gives the reviver no source.
const SOURCE_JSON = JSON as JSON & {
	rawJSON: (text: string) => unknown
	isRawJSON?: (value: unknown) => boolean
}

export type KeyValue = [key: string, value: string]

// a key read from the line, or one the query's parser added
export interface ExtractedField {
	key: string
	value: string
	// how the row writes the value
	display: string
	// the format the key was read in, or null for a key the parser added
	format: LineFormat | null
	// an object or array, which a source may split into one key per entry
	nested: boolean
	// a JSON null, which a source may not parse as a value at all
	isNull: boolean
}

// one row of a details table. filter is what its buttons add, or null
// when they are off, and then disabledReason says why.
export interface FieldRow {
	key: string
	value: string
	filter: Omit<LogFilter, "exclude"> | null
	disabledReason?: string
}

// extracted holds the fields from the line, which a search can match.
// fields are carried beside the line, so a search cannot match them. Every
// value is ready to show.
export interface LogSummary {
	message: string
	extracted: KeyValue[]
	fields: KeyValue[]
	labels: KeyValue[]
}

// the logs one query loaded, and whether it has logs left on either side
export interface QueryLogs {
	logs: Log[]
	hasMore: boolean
	hasPrevious?: boolean
}

export interface TextPart {
	text: string
	match: boolean
}

interface ReadLine {
	record: Record<string, unknown>
	format: LineFormat
	continuation: string
}

// summarizeLog splits a log into what its row shows. A JSON or logfmt line
// gives its message, and its other keys join the extracted fields. A field
// carried beside the line, such as structured metadata, stays out when the
// line holds that key with the same value. Any other line is its own
// message. A known level shows in the pill, so its keys stay out. An
// unknown one keeps them, so no part of the log goes missing.
export function summarizeLog(log: Log, dialect: LogDialect): LogSummary {
	const shown = (key: string) =>
		log.level === LogLevel.Unknown || !LEVEL_KEYS.has(key)
	const line = readLine(log, dialect)
	const fields = sortedEntries(log.fields)
	const parsed = sortedEntries(log.parsed ?? {})
	const messageKey = line
		? MESSAGE_KEYS.find((k) => typeof line.record[k] === "string")
		: undefined
	const message = line
		? messageKey
			? [String(line.record[messageKey]), line.continuation]
					.filter(Boolean)
					.join("\n")
			: line.continuation
		: log.line

	return {
		// a message of only white space is no message, so the row shows
		// nothing in its place
		message: message.trim() ? message : "",
		extracted: extract(line, parsed, dialect, true)
			.filter((f) => !(f.format && f.key === messageKey) && shown(f.key))
			.map((f): KeyValue => [f.key, f.display]),
		fields: fields
			.filter((pair) => shown(pair[0]) && !repeatsLine(pair, line))
			.map(displayPair),
		labels: sortedEntries(log.labels).map(displayPair),
	}
}

// extractedFields lists the keys of a JSON or logfmt line in their order,
// then the keys the query's parser added. A parser key that repeats a line
// key stays out. A key the source made from a nested value stays in,
// because it can be filtered on and the nested value cannot. A source that
// indexes every field lists a key that repeats a stored field once, as that
// field.
export function extractedFields(
	log: Log,
	dialect: LogDialect,
): ExtractedField[] {
	const line = readLine(log, dialect)
	const extracted = extract(
		line,
		sortedEntries(log.parsed ?? {}),
		dialect,
		false,
	)

	if (!dialect.indexesAllFields || !line) {
		return extracted
	}

	const fields = sortedEntries(log.fields)

	return extracted.filter(
		(f) =>
			!fields.some(
				(pair) =>
					pair[0] === f.key &&
					dialect.repeatsLineKey(pair, f.key, line.record[f.key], false),
			),
	)
}

// carriedFields lists the fields carried beside the line, by key
export function carriedFields(log: Log): KeyValue[] {
	return sortedEntries(log.fields)
}

// displayValue quotes a value when it is empty or holds white space, so the
// pairs stay apart. It adds no escapes, so the text reads as written.
export function displayValue(value: string): string {
	return value === "" || /\s/.test(value) ? `"${value}"` : value
}

// highlightParts splits text around every case-insensitive occurrence of
// any of the terms. Overlapping spans in original text coordinates are merged.
export function highlightParts(
	text: string,
	terms: readonly string[],
): TextPart[] {
	const loweredTerms = terms.map((t) => t.trim().toLowerCase()).filter(Boolean)
	if (!loweredTerms.length) {
		return [{ text, match: false }]
	}

	const lowerText = text.toLowerCase()
	const originalFrom: number[] = []
	const originalTo: number[] = []

	let offset = 0
	for (const character of text) {
		const end = offset + character.length
		const loweredChar = character.toLowerCase()
		for (let j = 0; j < loweredChar.length; j++) {
			originalFrom.push(offset)
			originalTo.push(end)
		}
		offset = end
	}

	const spans: Array<[number, number]> = []
	const hasAlignedMap = lowerText.length === originalFrom.length

	for (const term of loweredTerms) {
		let fromIndex = 0
		while (fromIndex < lowerText.length) {
			const matchIndex = lowerText.indexOf(term, fromIndex)
			if (matchIndex === -1) {
				break
			}
			const matchEnd = matchIndex + term.length
			const from = hasAlignedMap
				? (originalFrom[matchIndex] ?? matchIndex)
				: matchIndex
			const to = hasAlignedMap
				? (originalTo[matchEnd - 1] ?? matchEnd)
				: matchEnd
			if (to > from && from >= 0 && to <= text.length) {
				spans.push([from, to])
			}
			fromIndex = matchIndex + Math.max(term.length, 1)
		}
	}

	if (!spans.length) {
		return [{ text, match: false }]
	}

	spans.sort((a, b) => (a[0] !== b[0] ? a[0] - b[0] : a[1] - b[1]))
	const merged: Array<[number, number]> = [spans[0]!]
	for (let i = 1; i < spans.length; i++) {
		const [start, end] = spans[i]!
		const prev = merged[merged.length - 1]!
		if (start <= prev[1]) {
			prev[1] = Math.max(prev[1], end)
		} else {
			merged.push([start, end])
		}
	}

	const parts: TextPart[] = []
	let cursor = 0
	for (const [start, end] of merged) {
		if (cursor < start) {
			parts.push({ text: text.slice(cursor, start), match: false })
		}
		parts.push({ text: text.slice(start, end), match: true })
		cursor = end
	}
	if (cursor < text.length) {
		parts.push({ text: text.slice(cursor), match: false })
	}

	return parts
}

// firstMatch picks the earliest of the terms' next matches, and the
// longest term among those that match there
function firstMatch(
	terms: string[],
	next: number[],
): { from: number; to: number } | null {
	let best: { from: number; to: number } | null = null

	for (const [i, term] of terms.entries()) {
		const from = next[i] ?? -1
		if (from < 0) {
			continue
		}

		if (
			!best ||
			from < best.from ||
			(from === best.from && from + term.length > best.to)
		) {
			best = { from, to: from + term.length }
		}
	}

	return best
}

// mergeQueryLogs interleaves the logs each query loaded, in the order
// they were read: newest first or oldest first. A query with logs left
// past its loaded ones may still hold logs that belong before another
// query's last one, so the merge stops at the nearest point such a query
// has reached. A query with logs left before its loaded ones bounds the
// top of the merge the same way. A log two queries both matched shows
// once.
export function mergeQueryLogs(queries: QueryLogs[], order: LogOrder): Log[] {
	const past = pastIn(order)
	const { frontier, top } = mergeBounds(queries, order)
	const seen = new Set<string>()
	const merged: { log: Log; nanos: bigint }[] = []

	for (const query of queries) {
		for (const log of query.logs) {
			const nanos = timeNanos(log.time)

			if (
				seen.has(log.id) ||
				(frontier !== null && past(nanos, frontier)) ||
				(top !== null && past(top, nanos))
			) {
				continue
			}

			seen.add(log.id)
			merged.push({ log: log, nanos: nanos })
		}
	}

	// a stable sort keeps the source's order for logs sharing a time
	merged.sort((a, b) =>
		a.nanos === b.nanos ? 0 : past(a.nanos, b.nanos) ? 1 : -1,
	)

	return merged.map((m) => m.log)
}

// mergeBounds finds where the merge of the queries' logs stops. The
// frontier is the nearest point a query with logs left past its loaded
// ones has reached. The top is the same point for logs left before the
// loaded ones. Either is null when no query bounds that side.
export function mergeBounds(
	queries: QueryLogs[],
	order: LogOrder,
): { frontier: bigint | null; top: bigint | null } {
	const past = pastIn(order)
	let frontier: bigint | null = null
	let top: bigint | null = null

	for (const query of queries) {
		const last = query.logs.at(-1)
		const first = query.logs[0]

		if (query.hasMore && last) {
			const nanos = timeNanos(last.time)

			if (frontier === null || past(frontier, nanos)) {
				frontier = nanos
			}
		}

		if (query.hasPrevious && first) {
			const nanos = timeNanos(first.time)

			if (top === null || past(nanos, top)) {
				top = nanos
			}
		}
	}

	return { frontier: frontier, top: top }
}

// pastIn compares two times by reading order. It is true when a comes
// after b.
export function pastIn(order: LogOrder) {
	return (a: bigint, b: bigint) => (order === LogOrder.Asc ? a > b : a < b)
}

// timeNanos reads an RFC 3339 time as nanoseconds since the epoch. A Date
// would drop everything below a millisecond.
export function timeNanos(time: string): bigint {
	const fraction = /\.(\d+)/.exec(time)?.[1] ?? ""
	const millis = Date.parse(time.replace(/\.\d+/, ""))

	return (
		BigInt(Number.isNaN(millis) ? 0 : millis) * 1_000_000n +
		BigInt(fraction.padEnd(9, "0").slice(0, 9))
	)
}

// sortedEntries lists a record's pairs by key, so rows read the same way
// every time
export function sortedEntries(record: Record<string, string>): KeyValue[] {
	return Object.entries(record).sort(([a], [b]) => a.localeCompare(b))
}

function displayPair([key, value]: KeyValue): KeyValue {
	return [key, displayValue(value)]
}

// repeatsLine tells whether a field carried beside the line holds a key of
// the line with the same text. The row shows the pair once, from the line.
function repeatsLine([key, value]: KeyValue, line: ReadLine | null): boolean {
	if (!line || !Object.hasOwn(line.record, key)) {
		return false
	}

	return lineText(line.record[key]) === value
}

// lineText reads a value of a line as text. A nested value keeps the JSON it
// was written as.
function lineText(value: unknown): string {
	return typeof value === "string" ? value : JSON.stringify(value)
}

// extract leaves out the keys the source made from a nested value only when
// nestedRepeats is true
function extract(
	line: ReadLine | null,
	parsed: KeyValue[],
	dialect: LogDialect,
	nestedRepeats: boolean,
): ExtractedField[] {
	const fromLine = line
		? Object.entries(line.record).map(([key, value]): ExtractedField => {
				const text = lineText(value)

				return {
					key: key,
					value: text,
					display: typeof value === "string" ? displayValue(value) : text,
					format: line.format,
					nested:
						value !== null && typeof value === "object" && !isNumberText(value),
					isNull: value === null,
				}
			})
		: []
	const fromParser = parsed
		.filter(
			(pair) =>
				!(
					line &&
					Object.entries(line.record).some(([k, v]) =>
						dialect.repeatsLineKey(pair, k, v, nestedRepeats),
					)
				),
		)
		.map(([key, value]): ExtractedField => ({
			key: key,
			value: value,
			display: displayValue(value),
			format: null,
			nested: false,
			isNull: false,
		}))

	return [...fromLine, ...fromParser]
}

// readLine reads a JSON or logfmt line key by key, or gives null for any
// other line
function readLine(log: Log, dialect: LogDialect): ReadLine | null {
	const line = log.line

	const json = parseJSONObject(line)
	if (json) {
		return { record: json, format: LineFormat.JSON, continuation: "" }
	}

	// a strict parser stops at its first error, so later fields cannot
	// be offered as filters even when they look valid locally.
	if (dialect.logfmtParseFailed(log)) {
		return null
	}

	const newline = line.indexOf("\n")
	const firstLine = (newline < 0 ? line : line.slice(0, newline)).replace(
		/\r$/,
		"",
	)
	const logfmt = parseLogfmt(firstLine, log, dialect)

	return logfmt
		? {
				record: logfmt.record,
				format: LineFormat.Logfmt,
				continuation: [
					logfmt.rejected,
					newline < 0 ? "" : line.slice(newline + 1),
				]
					.filter(Boolean)
					.join("\n"),
			}
		: null
}

function parseJSONObject(text: string): Record<string, unknown> | null {
	if (!text.trimStart().startsWith("{")) {
		return null
	}

	try {
		const parsed: unknown = JSON.parse(text, keepNumberText)

		return parsed && typeof parsed === "object" && !Array.isArray(parsed)
			? (parsed as Record<string, unknown>)
			: null
	} catch {
		return null
	}
}

// keepNumberText keeps a number as written for sources that use its text.
// JSON.parse reads 25.0 as 25 and rounds integers past 2^53.
function keepNumberText(
	_key: string,
	value: unknown,
	context?: { source?: string },
): unknown {
	return typeof value === "number" && context?.source !== undefined
		? SOURCE_JSON.rawJSON(context.source)
		: value
}

export function isNumberText(value: unknown): boolean {
	return SOURCE_JSON.isRawJSON?.(value) ?? false
}

// sameValue tells whether a source's text for a value is the line's value.
// A source keeps a JSON number as it is written in the line, which can
// differ from how JavaScript writes it. So numbers compare by value.
export function sameValue(text: string, lineValue: unknown): boolean {
	if (typeof lineValue === "string") {
		return text === lineValue
	}

	if (typeof lineValue === "number" || isNumberText(lineValue)) {
		const value = numberValue(text)

		return value !== null && value === numberValue(JSON.stringify(lineValue))
	}

	return text === JSON.stringify(lineValue)
}

// numberValue writes JSON number text as its significant digits and an
// exponent, so equal numbers give the same text and no digit is lost
function numberValue(text: string): string | null {
	const match = NUMBER.exec(text)
	if (!match) {
		return null
	}

	const [, sign = "", whole = "", fraction = "", exponent = "0"] = match
	const digits = `${whole}${fraction}`.replace(/^0+/, "")
	const significant = digits.replace(/0+$/, "")
	const shift = digits.length - significant.length - fraction.length

	return significant
		? `${sign}${significant}e${BigInt(exponent) + BigInt(shift)}`
		: "0"
}

// parseLogfmt keeps the value of a repeated key that the source keeps. A
// source that keeps the first valid value may still replace an empty one,
// unless its parser explicitly retained it.
function parseLogfmt(
	line: string,
	log: Log,
	dialect: LogDialect,
): { record: Record<string, string>; rejected: string } | null {
	const values = new Map<string, string>()
	const rejected: string[] = []
	let at = 0

	while (/\S/.test(line.slice(at))) {
		dialect.logfmtPair.lastIndex = at
		const match = dialect.logfmtPair.exec(line)
		if (!match) {
			return null
		}

		const [, key = "", raw = ""] = match
		const value = dialect.decodeLogfmtValue(raw)

		if (value === null) {
			rejected.push(match[0].trimStart())
		} else if (
			dialect.logfmtKeepsLastValue ||
			!values.has(key) ||
			(values.get(key) === "" &&
				log.parsed?.[dialect.lineKeyName(key, log)] !== "")
		) {
			values.set(key, value)
		}

		at = dialect.logfmtPair.lastIndex
	}

	return values.size
		? { record: Object.fromEntries(values), rejected: rejected.join(" ") }
		: null
}