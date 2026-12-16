import type { KeyValue } from "./rows"

// the formats the view reads a line in, key by key
export enum LineFormat {
	JSON = "json",
	Logfmt = "logfmt",
}

// the reasons a source cannot filter on a key of a log's line
export enum UnreadLineKeyReason {
	// the source reads a different value for the key than the view shows
	ValueDiffers = "value-differs",
	// the source never reads keys from the line
	Unindexed = "unindexed",
}

// a filter a reader added from a line's fields. It narrows only the view
// it was added in and is never saved with the block.
export interface LogFilter {
	key: string
	value: string
	// a field the source answers from its index
	indexed: boolean
	exclude: boolean
	// the format of the line the key was read from. A source that reads
	// keys only when the query asks for them uses it to read the key.
	format?: LineFormat
}

// LogDialect holds what the view needs to know about a log source's query
// language and how the source names the keys it parses
export interface LogDialect {
	// withViewFilters returns the query with ANSI color codes removed from
	// its lines, narrowed by the view's filters and search
	withViewFilters(query: string, filters: LogFilter[], search: string): string
	// searchTerms splits the search into the texts the source matches, so
	// the view marks each of them
	searchTerms(search: string): string[]
	// canFilterLineKey tells whether a filter on a key read from a line of
	// the given format can run on the query
	canFilterLineKey(query: string, format: LineFormat): boolean
	// lineKeyName names a key read from the log's line the way the source
	// names it once parsed
	lineKeyName(key: string, log: Log): string
	// readsLineKey tells whether the source reads this key of the log's line
	// in the given format, with the value the view shows. The view reads
	// some lines differently from a source.
	readsLineKey(
		log: Log,
		format: LineFormat,
		key: string,
		value: string,
	): boolean
	// logfmtParseFailed reports whether the source stopped parsing the line
	logfmtParseFailed(log: Log): boolean
	// decodeLogfmtValue reads a value as the source does, or gives null
	// when the source would reject it
	decodeLogfmtValue(raw: string): string | null
	// repeatsLineKey tells whether a key the source parsed repeats a key of
	// the line. A key the source made from a nested value counts only when
	// nested is true.
	repeatsLineKey(
		parsed: KeyValue,
		lineKey: string,
		lineValue: unknown,
		nested: boolean,
	): boolean
	// logfmtPair reads one logfmt pair, as a key and a raw value. It is
	// sticky, because the line is read pair by pair.
	logfmtPair: RegExp
	// logfmtKeepsLastValue tells which value the source keeps for a logfmt
	// key that the line repeats. It is the last one when true, and the
	// first one otherwise.
	logfmtKeepsLastValue: boolean
	// keepsLineKeyNames tells whether a key read from the line keeps its
	// name, so a field and a line key can share one
	keepsLineKeyNames: boolean
	// indexesAllFields tells whether the source indexes every field, and not
	// only the ones that identify a stream
	indexesAllFields: boolean
	// hasLabels tells whether the source gives a log labels, the indexed
	// fields that identify where it came from
	hasLabels: boolean
	// unreadLineKeyReason says why the source cannot filter on a key of the
	// line that readsLineKey refuses
	unreadLineKeyReason: UnreadLineKeyReason
}

// wholeSearch gives the search as one text, for a source that matches it
// whole
export function wholeSearch(search: string): string[] {
	const term = search.trim()

	return term ? [term] : []
}
