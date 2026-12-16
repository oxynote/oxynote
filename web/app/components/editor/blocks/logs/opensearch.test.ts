import { describe, it } from "vitest"
import { LineFormat, type LogFilter } from "./dialect"
import { extractedFields } from "./rows"
import { openSearchDialect } from "./opensearch"

const LOG: Log = {
	id: "log-1",
	time: "2026-01-01T12:00:00Z",
	level: LogLevel.Info,
	line: "",
	labels: {},
	fields: { status: "field" },
}

describe("openSearchDialect.withViewFilters", () => {
	it.for([
		{
			name: "keeps the query when nothing narrows it",
			input: { query: "level:error", filters: [], search: "  " },
			expected: "level:error",
		},
		{
			name: "adds a filter as a phrase on its field",
			input: {
				query: "level:error",
				filters: [filter("env", "prod")],
				search: "",
			},
			expected: '(level:error) AND env:"prod"',
		},
		{
			name: "negates an excluding filter",
			input: {
				query: "level:error",
				filters: [filter("env", "prod", true)],
				search: "",
			},
			expected: '(level:error) AND NOT env:"prod"',
		},
		{
			name: "keeps an OR in the query apart from the filters",
			input: {
				query: "a OR b",
				filters: [filter("env", "prod")],
				search: "",
			},
			expected: '(a OR b) AND env:"prod"',
		},
		{
			name: "drops an empty query",
			input: { query: " ", filters: [filter("env", "prod")], search: "" },
			expected: 'env:"prod"',
		},
		{
			name: "drops a query that matches every log",
			input: { query: "*", filters: [], search: "timeout" },
			expected: '(*timeout* OR "timeout")',
		},
		{
			name: "escapes the syntax characters of a field name",
			input: {
				query: "",
				filters: [filter("http.status-code (raw)", "500")],
				search: "",
			},
			expected: String.raw`http.status\-code\ \(raw\):"500"`,
		},
		{
			name: "escapes quotes and backslashes in a value",
			input: {
				query: "",
				filters: [filter("path", String.raw`C:\a "b"`)],
				search: "",
			},
			expected: String.raw`path:"C:\\a \"b\""`,
		},
		{
			name: "adds the search after the filters",
			input: {
				query: "error",
				filters: [filter("env", "prod"), filter("zone", "eu", true)],
				search: " disk full ",
			},
			expected:
				'(error) AND env:"prod" AND NOT zone:"eu" AND (*disk* OR "disk") AND (*full* OR "full")',
		},
		{
			name: "escapes the syntax characters of a search word",
			input: { query: "", filters: [], search: '/api/x* a"b' },
			expected: String.raw`(*\/api\/x\** OR "/api/x*") AND (*a\"b* OR "a\"b")`,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(
			openSearchDialect.withViewFilters(
				input.query,
				input.filters,
				input.search,
			),
		).toBe(expected)
	})
})

describe("openSearchDialect.searchTerms", () => {
	it.for([
		{ name: "an empty search", input: "  ", expected: [] },
		{ name: "one word", input: " reque ", expected: ["reque"] },
		{
			name: "several words",
			input: "reque  users\t/api",
			expected: ["reque", "users", "/api"],
		},
	])("splits $name into words", ({ input, expected }, { expect }) => {
		expect(openSearchDialect.searchTerms(input)).toEqual(expected)
	})
})

describe("openSearchDialect.readsLineKey", () => {
	it.for([LineFormat.JSON, LineFormat.Logfmt])(
		"never reads a key of a %s line",
		(format, { expect }) => {
			expect(
				openSearchDialect.readsLineKey(
					{ ...LOG, line: '{"status":200}' },
					format,
					"status",
					"200",
				),
			).toBe(false)
		},
	)
})

describe("openSearchDialect.decodeLogfmtValue", () => {
	it.for([
		{ name: "keeps a bare value as written", raw: "a\\nb", expected: "a\\nb" },
		{
			name: "reads the escapes of a quoted value",
			raw: '"a\\"b"',
			expected: 'a"b',
		},
		{
			name: "gives null for a broken quoted value",
			raw: '"a\\x"',
			expected: null,
		},
	])("$name", ({ raw, expected }, { expect }) => {
		expect(openSearchDialect.decodeLogfmtValue(raw)).toBe(expected)
	})
})

describe("openSearchDialect.repeatsLineKey", () => {
	it.for([
		{
			name: "is true for the same key and value",
			field: "status",
			value: "ok",
			expected: true,
		},
		{
			name: "is false for another value",
			field: "status",
			value: "failed",
			expected: false,
		},
		{
			name: "is false for another key",
			field: "state",
			value: "ok",
			expected: false,
		},
	])("$name", ({ field, value, expected }, { expect }) => {
		expect(
			openSearchDialect.repeatsLineKey([field, value], "status", "ok", false),
		).toBe(expected)
	})
})

describe("openSearchDialect.logfmtPair", () => {
	it("splits a logfmt line into its keys", ({ expect }) => {
		const fields = extractedFields(
			{ ...LOG, line: 'code=200 msg="disk full"' },
			openSearchDialect,
		)

		expect(fields.map((f) => [f.key, f.value])).toEqual([
			["code", "200"],
			["msg", "disk full"],
		])
	})
})

function filter(key: string, value: string, exclude = false): LogFilter {
	return { key, value, indexed: true, exclude }
}
