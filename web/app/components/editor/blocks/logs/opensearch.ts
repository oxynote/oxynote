import type { LogDialect, LogFilter } from "./dialect"
import { sameValue, type KeyValue } from "./rows"

// the characters Lucene reads as syntax in a term. A backslash before one
// makes Lucene read it as text.
const LUCENE_SPECIAL = /[\s+\-&|!(){}[\]^"~*?:\\/<>=]/g

// one logfmt pair: a key, then a quoted or a bare value. A bare value ends
// at white space. OpenSearch never reads logfmt, so this only splits a
// line for the view.
const LOGFMT_PAIR = /\s*([^\s="]+)=("(?:[^"\\]|\\.)*"|[^\s"]*)(?=\s|$)/y

// openSearchDialect writes Lucene for OpenSearch's query_string query.
// OpenSearch indexes every field of a log and never reads the line, so a
// key read from the line cannot be filtered on.
export const openSearchDialect: LogDialect = {
	withViewFilters,
	canFilterLineKey: () => true,
	lineKeyName: (key) => key,
	readsLineKey: () => false,
	logfmtParseFailed: () => false,
	decodeLogfmtValue,
	repeatsLineKey,
	logfmtPair: LOGFMT_PAIR,
	logfmtKeepsLastValue: true,
	keepsLineKeyNames: true,
	indexesAllFields: true,
}

// withViewFilters returns the query narrowed by the view's filters and
// search, all joined with AND. The query goes in parentheses, so an OR in
// it does not bind to a filter. An empty query matches every log, so then
// the filters stand alone.
//
// A filter is a phrase match on its field, as OpenSearch Dashboards writes
// one. The search is a phrase without a field, which OpenSearch matches
// against the message field. OpenSearch cannot remove ANSI color codes,
// so the query is otherwise left as it is.
function withViewFilters(
	query: string,
	filters: LogFilter[],
	search: string,
): string {
	const clauses = filters.map(
		(f) => `${f.exclude ? "NOT " : ""}${escapeName(f.key)}:${phrase(f.value)}`,
	)
	const term = search.trim()

	if (term) {
		clauses.push(phrase(term))
	}

	if (!clauses.length) {
		return query
	}

	const trimmed = query.trim()
	const all =
		trimmed && trimmed !== "*" ? [`(${trimmed})`, ...clauses] : clauses

	return all.join(" AND ")
}

// decodeLogfmtValue reads a quoted value as JSON text and keeps a bare one
// as written. It gives null for a quoted value JSON cannot read.
function decodeLogfmtValue(raw: string): string | null {
	if (!raw.startsWith('"')) {
		return raw
	}

	try {
		return String(JSON.parse(raw))
	} catch {
		return null
	}
}

// repeatsLineKey tells whether a field of the log is a key of its line
// with the same value. OpenSearch names a nested field by its path, so a
// field never stands for a whole nested value.
function repeatsLineKey(
	[key, value]: KeyValue,
	lineKey: string,
	lineValue: unknown,
): boolean {
	return key === lineKey && sameValue(value, lineValue)
}

// escapeName writes a field name as Lucene reads it, so a name such as
// http.status-code stays one field
function escapeName(name: string): string {
	return name.replace(LUCENE_SPECIAL, "\\$&")
}

// phrase writes a value as a Lucene phrase, which matches the value's
// words in order
function phrase(value: string): string {
	return `"${value.replace(/[\\"]/g, "\\$&")}"`
}
