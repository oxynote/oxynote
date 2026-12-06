import { describe, it } from "vitest"
import { LineFormat, type LogFilter } from "./dialect"
import { lokiDialect } from "./loki"

// 25.0 as the line writes it
const RAW_25 = (JSON as JSON & { rawJSON: (text: string) => unknown }).rawJSON(
	"25.0",
)

// an integer past 2^53 as the line writes it
const RAW_BIG = (JSON as JSON & { rawJSON: (text: string) => unknown }).rawJSON(
	"9007199254740993",
)

describe("lokiDialect.withViewFilters", () => {
	it.for([
		{
			name: "removes color codes after the stages of the query",
			input: {
				query: '{job="api"} |= "x" | logfmt | a="1"',
				filters: [],
				search: "",
			},
			expected: '{job="api"} |= "x" | logfmt | a="1"\n| decolorize',
		},
		{
			name: "starts its stages on a new line after a comment",
			input: {
				query: '{job="api"} # all logs',
				filters: [filter("status", "500")],
				search: "",
			},
			expected: '{job="api"} # all logs\n| decolorize | status="500"',
		},
		{
			name: "returns a metric query unchanged",
			input: {
				query: 'sum(rate({job="api"}[5m]))',
				filters: [],
				search: "",
			},
			expected: 'sum(rate({job="api"}[5m]))',
		},
		{
			name: "returns a log query in parentheses unchanged",
			input: { query: '({job="api"} |= "x")', filters: [], search: "" },
			expected: '({job="api"} |= "x")',
		},
		{
			name: "returns a query whose selector does not close unchanged",
			input: { query: '{job="api"', filters: [], search: "" },
			expected: '{job="api"',
		},
		{
			name: "joins an indexed filter after the selector's matchers",
			input: {
				query: '{job="api"}',
				filters: [filter("env", "prod", { indexed: true })],
				search: "",
			},
			expected: '{job="api", env="prod"}\n| decolorize',
		},
		{
			name: "joins an excluding indexed filter as a negative matcher",
			input: {
				query: '{job="api"}',
				filters: [filter("env", "prod", { indexed: true, exclude: true })],
				search: "",
			},
			expected: '{job="api", env!="prod"}\n| decolorize',
		},
		{
			name: "fills an empty selector with only the indexed filters",
			input: {
				query: "{ }",
				filters: [
					filter("env", "prod", { indexed: true }),
					filter("job", "api", { indexed: true }),
				],
				search: "",
			},
			expected: '{env="prod", job="api"}\n| decolorize',
		},
		{
			name: "keeps the pipeline after the selector",
			input: {
				query: 'sum(count_over_time({job="api"} |= "x" [5m]))',
				filters: [filter("env", "prod", { indexed: true })],
				search: "",
			},
			expected: 'sum(count_over_time({job="api", env="prod"} |= "x" [5m]))',
		},
		{
			name: "skips braces inside a double-quoted value",
			input: {
				query: '{job="a{b}"}',
				filters: [filter("env", "prod", { indexed: true })],
				search: "",
			},
			expected: '{job="a{b}", env="prod"}\n| decolorize',
		},
		{
			name: "skips an escaped quote inside a double-quoted value",
			input: {
				query: '{job="a\\"}"}',
				filters: [filter("env", "prod", { indexed: true })],
				search: "",
			},
			expected: '{job="a\\"}", env="prod"}\n| decolorize',
		},
		{
			name: "skips braces inside a backtick value",
			input: {
				query: "{job=`a}\\`}",
				filters: [filter("env", "prod", { indexed: true })],
				search: "",
			},
			expected: '{job=`a}\\`, env="prod"}\n| decolorize',
		},
		{
			name: "appends a non-indexed filter as a label filter",
			input: {
				query: '{job="api"}',
				filters: [filter("status", "500")],
				search: "",
			},
			expected: '{job="api"}\n| decolorize | status="500"',
		},
		{
			name: "appends an excluding non-indexed filter as a negative label filter",
			input: {
				query: '{job="api"}',
				filters: [filter("status", "500", { exclude: true })],
				search: "",
			},
			expected: '{job="api"}\n| decolorize | status!="500"',
		},
		{
			name: "appends an indexed filter as a label filter when no selector closes",
			input: {
				query: '{job="api"',
				filters: [filter("env", "prod", { indexed: true })],
				search: "",
			},
			expected: '{job="api" | env="prod"',
		},
		{
			name: "escapes backslashes and quotes in a filter value",
			input: {
				query: "{}",
				filters: [
					filter("path", 'C:\\a "b"', { indexed: true }),
					filter("msg", 'say "hi"'),
				],
				search: "",
			},
			expected: '{path="C:\\\\a \\"b\\""}\n| decolorize | msg="say \\"hi\\""',
		},
		{
			name: "escapes a newline and a tab in a filter value and the search",
			input: {
				query: "{}",
				filters: [filter("msg", "a\nb\tc")],
				search: "x\ny",
			},
			expected:
				'{}\n| decolorize | msg="a\\nb\\tc" | line_format "{{__line__}}" |~ "(?i)x\\ny"',
		},
		{
			name: "appends a trimmed search as a case-insensitive line filter",
			input: { query: '{job="api"}', filters: [], search: "  timeout " },
			expected:
				'{job="api"}\n| decolorize | line_format "{{__line__}}" |~ "(?i)timeout"',
		},
		{
			name: "escapes regex metacharacters and quotes in the search",
			input: { query: "{}", filters: [], search: 'a.b(c)*"d"' },
			expected:
				'{}\n| decolorize | line_format "{{__line__}}" |~ "(?i)a\\\\.b\\\\(c\\\\)\\\\*\\"d\\""',
		},
		{
			name: "ignores a blank search",
			input: { query: "{}", filters: [], search: " \t" },
			expected: "{}\n| decolorize",
		},
		{
			name: "applies selector matchers, then label filters in order, then the search",
			input: {
				query: '{job="api"} | json',
				filters: [
					filter("status", "500"),
					filter("env", "prod", { indexed: true }),
					filter("route", "/health", { exclude: true }),
				],
				search: "slow",
			},
			expected:
				'{job="api", env="prod"} | json\n| decolorize | status="500" | route!="/health" | line_format "{{__line__}}" |~ "(?i)slow"',
		},
		{
			name: "adds the parser a line key needs after the color codes are removed",
			input: {
				query: '{job="api"} |= "x"',
				filters: [filter("user", "bob", { format: LineFormat.Logfmt })],
				search: "",
			},
			expected: '{job="api"} |= "x"\n| decolorize | logfmt | user="bob"',
		},
		{
			name: "adds each parser once, after the joined indexed filters",
			input: {
				query: '{job="api"}',
				filters: [
					filter("env", "prod", { indexed: true }),
					filter("a", "1", { format: LineFormat.JSON }),
					filter("b", "2", { format: LineFormat.JSON }),
				],
				search: "",
			},
			expected: '{job="api", env="prod"}\n| decolorize | json | a="1" | b="2"',
		},
		{
			name: "adds no parser when the query has one",
			input: {
				query: '{job="api"} | json',
				filters: [filter("user", "bob", { format: LineFormat.JSON })],
				search: "",
			},
			expected: '{job="api"} | json\n| decolorize | user="bob"',
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(
			lokiDialect.withViewFilters(input.query, input.filters, input.search),
		).toBe(expected)
	})
})

describe("lokiDialect.canFilterLineKey", () => {
	it.for([
		{ query: '{job="api"}', format: LineFormat.JSON, expected: true },
		{ query: '{job="api"} | json', format: LineFormat.JSON, expected: true },
		{
			query: '{job="api"} | logfmt --strict',
			format: LineFormat.Logfmt,
			expected: true,
		},
		{
			query: '{job="api"} | line_format "{{.x}}"',
			format: LineFormat.JSON,
			expected: false,
		},
		{
			query: '{job="api"} | json | line_format "{{.x}}"',
			format: LineFormat.JSON,
			expected: false,
		},
		{
			query: '{job="api"} | decolorize',
			format: LineFormat.Logfmt,
			expected: false,
		},
		{ query: '{job="api"} | json', format: LineFormat.Logfmt, expected: false },
		{
			query: '{job="api"} | pattern "<a>"',
			format: LineFormat.JSON,
			expected: false,
		},
		{
			query: '{job="api"} | json user="u"',
			format: LineFormat.JSON,
			expected: false,
		},
		{
			query: '{job="api"} | drop user',
			format: LineFormat.JSON,
			expected: false,
		},
		{
			query: '{job="api"} | json | label_format a=b',
			format: LineFormat.JSON,
			expected: false,
		},
		{ query: '{job="api" |', format: LineFormat.JSON, expected: false },
	])(
		"is $expected for $format keys and $query",
		({ query, format, expected }, { expect }) => {
			expect(lokiDialect.canFilterLineKey(query, format)).toBe(expected)
		},
	)
})

describe("lokiDialect.lineKeyName", () => {
	it.for([
		{ input: "user", expected: "user" },
		{ input: "http.status", expected: "http_status" },
		{ input: "2xx", expected: "_2xx" },
		{ input: "app", expected: "app_extracted" },
		{ input: "trace-id", expected: "trace_id_extracted" },
		{ input: "constructor", expected: "constructor" },
	])("names $input as $expected", ({ input, expected }, { expect }) => {
		const log: Log = {
			id: "l1",
			time: "2026-01-01T12:00:00Z",
			level: LogLevel.Info,
			line: "",
			labels: { app: "api" },
			fields: { trace_id: "abc" },
		}

		expect(lokiDialect.lineKeyName(input, log)).toBe(expected)
	})
})

describe("lokiDialect.readsLineKey", () => {
	it("reads the key of a JSON line that starts with white space", ({
		expect,
	}) => {
		const log: Log = {
			id: "l1",
			time: "2026-01-01T12:00:00Z",
			level: LogLevel.Info,
			line: ' {"status":200}',
			labels: {},
			fields: {},
		}

		expect(
			lokiDialect.readsLineKey(log, LineFormat.JSON, "status", "200"),
		).toBe(true)
	})

	it("rejects a line key whose parsed label still holds uncleaned escape bytes", ({
		expect,
	}) => {
		const log: Log = {
			id: "l2",
			time: "2026-01-01T12:00:00Z",
			level: LogLevel.Info,
			line: 'user="bob"',
			labels: {},
			fields: {},
			parsed: { user: "\x1b[31mbob\x1b[0m" },
		}

		expect(
			lokiDialect.readsLineKey(log, LineFormat.Logfmt, "user", "bob"),
		).toBe(false)
	})

	it("rejects a line key missing from parsed labels when escape bytes renamed the key", ({
		expect,
	}) => {
		const log: Log = {
			id: "l2b",
			time: "2026-01-01T12:00:00Z",
			level: LogLevel.Info,
			line: "user=bob",
			labels: {},
			fields: {},
			parsed: { _31muser: "bob\x1b[0m" },
		}

		expect(
			lokiDialect.readsLineKey(log, LineFormat.Logfmt, "user", "bob"),
		).toBe(false)
	})

	it("allows a line key when the parsed label has the same value", ({
		expect,
	}) => {
		const log: Log = {
			id: "l3",
			time: "2026-01-01T12:00:00Z",
			level: LogLevel.Info,
			line: 'user="bob"',
			labels: {},
			fields: {},
			parsed: { user: "bob" },
		}

		expect(
			lokiDialect.readsLineKey(log, LineFormat.Logfmt, "user", "bob"),
		).toBe(true)
	})
})

describe("lokiDialect.logfmtParseFailed", () => {
	it.for([
		{
			name: "detects a logfmt parser error",
			parsed: { __error__: "LogfmtParserErr" },
			expected: true,
		},
		{
			name: "ignores an error from another parser",
			parsed: { __error__: "JSONParserErr" },
			expected: false,
		},
		{
			name: "reports success without parsed fields",
			parsed: undefined,
			expected: false,
		},
	])("$name", ({ parsed, expected }, { expect }) => {
		const log: Log = {
			id: "l1",
			time: "2026-01-01T12:00:00Z",
			level: LogLevel.Info,
			line: "",
			labels: {},
			fields: {},
			parsed,
		}

		expect(lokiDialect.logfmtParseFailed(log)).toBe(expected)
	})
})

describe("lokiDialect.decodeLogfmtValue", () => {
	it.for([
		{ name: "keeps a valid bare value", input: "billing", expected: "billing" },
		{
			name: "rejects an equals sign in a bare value",
			input: "bad=value",
			expected: null,
		},
		{
			name: "rejects an invalid quoted escape",
			input: String.raw`"bad\q"`,
			expected: null,
		},
		{
			name: "decodes an escaped apostrophe",
			input: String.raw`"a\'b"`,
			expected: "a'b",
		},
		{
			name: "decodes an escaped backslash before an apostrophe",
			input: String.raw`"a\\'b"`,
			expected: String.raw`a\'b`,
		},
		{
			name: "accepts a literal tab in a quoted value",
			input: '"a\tb"',
			expected: "a\tb",
		},
		{
			name: "replaces a lone surrogate with a space",
			input: String.raw`"a\ud800b"`,
			expected: "a b",
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(lokiDialect.decodeLogfmtValue(input)).toBe(expected)
	})
})

describe("lokiDialect.repeatsLineKey", () => {
	it.for([
		{
			name: "is true for the same key and text",
			input: {
				parsed: ["msg", "m"],
				lineKey: "msg",
				lineValue: "m",
				nested: true,
			},
			expected: true,
		},
		{
			name: "is false for the same key with other text",
			input: {
				parsed: ["msg", "x"],
				lineKey: "msg",
				lineValue: "m",
				nested: true,
			},
			expected: false,
		},
		{
			name: "is true for a key Loki renamed",
			input: {
				parsed: ["http_status", "200"],
				lineKey: "http.status",
				lineValue: "200",
				nested: true,
			},
			expected: true,
		},
		{
			name: "is true for a key Loki marked as clashing",
			input: {
				parsed: ["msg_extracted", "m"],
				lineKey: "msg",
				lineValue: "m",
				nested: true,
			},
			expected: true,
		},
		{
			name: "compares a number by value, however Loki writes it",
			input: {
				parsed: ["n", "1e300"],
				lineKey: "n",
				lineValue: 1e300,
				nested: true,
			},
			expected: true,
		},
		{
			name: "compares a number kept as written by value",
			input: {
				parsed: ["ms", "25"],
				lineKey: "ms",
				lineValue: RAW_25,
				nested: true,
			},
			expected: true,
		},
		{
			name: "compares a large integer written another way exactly",
			input: {
				parsed: ["id", "0.9007199254740993e16"],
				lineKey: "id",
				lineValue: RAW_BIG,
				nested: true,
			},
			expected: true,
		},
		{
			name: "is false for a large integer the parser gave another value",
			input: {
				parsed: ["id", "9007199254740992"],
				lineKey: "id",
				lineValue: RAW_BIG,
				nested: true,
			},
			expected: false,
		},
		{
			name: "is false for a large decimal the parser gave another value",
			input: {
				parsed: ["id", "9007199254740992.0"],
				lineKey: "id",
				lineValue: RAW_BIG,
				nested: true,
			},
			expected: false,
		},
		{
			name: "is false for a large exponent the parser gave another value",
			input: {
				parsed: ["id", "1e9007199254740992"],
				lineKey: "id",
				lineValue: (
					JSON as JSON & { rawJSON: (text: string) => unknown }
				).rawJSON("1e9007199254740993"),
				nested: true,
			},
			expected: false,
		},
		{
			name: "is false for a key that only starts like a number key",
			input: {
				parsed: ["ms_x", "25"],
				lineKey: "ms",
				lineValue: RAW_25,
				nested: true,
			},
			expected: false,
		},
		{
			name: "is false for a number the parser gave another value",
			input: {
				parsed: ["count", "two"],
				lineKey: "count",
				lineValue: 1,
				nested: true,
			},
			expected: false,
		},
		{
			name: "compares a boolean by its JSON text",
			input: {
				parsed: ["ok", "true"],
				lineKey: "ok",
				lineValue: true,
				nested: true,
			},
			expected: true,
		},
		{
			name: "is true for a key Loki made from a nested value",
			input: {
				parsed: ["user_id", "1"],
				lineKey: "user",
				lineValue: { id: 1 },
				nested: true,
			},
			expected: true,
		},
		{
			name: "is false for a key Loki made from a nested value when nested keys stay",
			input: {
				parsed: ["user_id", "1"],
				lineKey: "user",
				lineValue: { id: 1 },
				nested: false,
			},
			expected: false,
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(
			lokiDialect.repeatsLineKey(
				input.parsed as [string, string],
				input.lineKey,
				input.lineValue,
				input.nested,
			),
		).toBe(expected)
	})
})

function filter(
	key: string,
	value: string,
	options: { indexed?: boolean; exclude?: boolean; format?: LineFormat } = {},
): LogFilter {
	return {
		key,
		value,
		indexed: options.indexed ?? false,
		exclude: options.exclude ?? false,
		...(options.format ? { format: options.format } : {}),
	}
}
