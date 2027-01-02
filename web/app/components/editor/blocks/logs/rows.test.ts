import { describe, it, vi } from "vitest"
import {
	carriedFields,
	displayValue,
	extractedFields,
	highlightParts,
	mergeBounds,
	mergeQueryLogs,
	pastIn,
	sameValue,
	sortedEntries,
	summarizeLog,
	timeNanos,
	type KeyValue,
	type LogSummary,
} from "./rows"
import { LineFormat, UnreadLineKeyReason, type LogDialect } from "./dialect"

const NOON_MILLIS = BigInt(Date.UTC(2026, 0, 1, 12, 0, 0))
// 25.0 as the line writes it
const RAW_25 = (JSON as JSON & { rawJSON: (text: string) => unknown }).rawJSON(
	"25.0",
)
const MULTILINE_LOGFMT = [
	'level=error msg="charge failed" provider=cardsim duration_ms=3687',
	"java.sql.SQLTransientConnectionException: timed out",
	"\tat shop.payments.ChargeService.authorize(ChargeService.java:142)",
].join("\n")
// a source that names a parsed key as the line does, so these tests read
// only the generic rules
const EXACT_DIALECT: LogDialect = {
	withViewFilters: (query) => query,
	searchTerms: (search) => [search],
	canFilterLineKey: () => true,
	lineKeyName: (key) => key,
	readsLineKey: () => true,
	logfmtParseFailed: () => false,
	decodeLogfmtValue,
	repeatsLineKey: ([key, value], lineKey, lineValue) =>
		key === lineKey && (typeof lineValue !== "string" || lineValue === value),
	logfmtPair: /\s*([^\s="]+)=("(?:[^"\\]|\\.)*"|[^\s"]*)(?=\s|$)/y,
	logfmtKeepsLastValue: false,
	keepsLineKeyNames: false,
	indexesAllFields: false,
	hasLabels: true,
	unreadLineKeyReason: UnreadLineKeyReason.ValueDiffers,
}
// a source that indexes every field, and names the keys of a nested value
// with a dot
const INDEXING_DIALECT: LogDialect = {
	...EXACT_DIALECT,
	repeatsLineKey: ([key, value], lineKey, lineValue, nested) =>
		key === lineKey
			? value ===
				(typeof lineValue === "string" ? lineValue : JSON.stringify(lineValue))
			: nested && key.startsWith(`${lineKey}.`),
	keepsLineKeyNames: true,
	indexesAllFields: true,
}
const UNPACKED_LOG = {
	id: "unpacked",
	line: '{"msg":"m","status":500,"user":{"id":1}}',
	fields: { status: "500", "user.id": "1", region: "eu" },
}

describe("summarizeLog", () => {
	it.for<{
		name: string
		input: Pick<Log, "line" | "labels" | "fields"> &
			Partial<Pick<Log, "level" | "parsed">>
		expected: LogSummary
	}>([
		{
			name: "keeps a plain line as its message with its fields by key",
			input: {
				line: "GET /health 200",
				labels: { job: "api", env: "prod" },
				fields: { status: "200", method: "GET", level: "info" },
			},
			expected: {
				message: "GET /health 200",
				extracted: [],
				fields: [
					["method", "GET"],
					["status", "200"],
				],
				labels: [
					["env", "prod"],
					["job", "api"],
				],
			},
		},
		{
			name: "shows the keys a parser took from a plain line",
			input: {
				line: "GET /health 200",
				labels: {},
				fields: {},
				parsed: { status: "200", method: "GET" },
			},
			expected: {
				message: "GET /health 200",
				extracted: [
					["method", "GET"],
					["status", "200"],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "splits a logfmt line and leaves out the parser keys it repeats",
			input: {
				level: LogLevel.Error,
				line: 'level=error msg="value out of range" value=+Inf',
				labels: {},
				fields: { trace_id: "abc" },
				parsed: { level: "error", msg: "value out of range", value: "+Inf" },
			},
			expected: {
				message: "value out of range",
				extracted: [["value", "+Inf"]],
				fields: [["trace_id", "abc"]],
				labels: [],
			},
		},
		{
			name: "splits the logfmt header from its stack trace and parser fields",
			input: {
				level: LogLevel.Error,
				line: MULTILINE_LOGFMT,
				labels: {},
				fields: {},
				parsed: {
					level: "error",
					msg: "charge failed",
					provider: "cardsim",
					duration_ms: "3687",
				},
			},
			expected: {
				message: [
					"charge failed",
					"java.sql.SQLTransientConnectionException: timed out",
					"\tat shop.payments.ChargeService.authorize(ChargeService.java:142)",
				].join("\n"),
				extracted: [
					["provider", "cardsim"],
					["duration_ms", "3687"],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "keeps a parser key whose value differs from the line",
			input: {
				line: "status=200",
				labels: {},
				fields: {},
				parsed: { status: "500" },
			},
			expected: {
				message: "",
				extracted: [
					["status", "200"],
					["status", "500"],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "reads quoted logfmt values and keeps invalid escapes visible",
			input: {
				line: 'msg="say \\"hi\\"" empty= spaced="two words" go="\\x01"',
				labels: {},
				fields: {},
			},
			expected: {
				message: 'say "hi"\ngo="\\x01"',
				extracted: [
					["empty", '""'],
					["spaced", '"two words"'],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "skips an empty value of a repeated logfmt key",
			input: {
				line: 'component= component=billing attempt="" attempt=1',
				labels: {},
				fields: {},
			},
			expected: {
				message: "",
				extracted: [
					["component", "billing"],
					["attempt", "1"],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "keeps the first value of a repeated logfmt key",
			input: {
				line: "component=billing component=stripe-client attempt=1 attempt=2",
				labels: {},
				fields: {},
			},
			expected: {
				message: "",
				extracted: [
					["component", "billing"],
					["attempt", "1"],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "keeps a line with a word outside logfmt pairs as plain text",
			input: { line: "user=bob logged in", labels: {}, fields: {} },
			expected: {
				message: "user=bob logged in",
				extracted: [],
				fields: [],
				labels: [],
			},
		},
		{
			name: "keeps the level keys when the level is unknown",
			input: {
				level: LogLevel.Unknown,
				line: "level=notice msg=hi",
				labels: {},
				fields: { detected_level: "notice" },
				parsed: { level: "notice" },
			},
			expected: {
				message: "hi",
				extracted: [["level", "notice"]],
				fields: [["detected_level", "notice"]],
				labels: [],
			},
		},
		{
			name: "gives a line of only white space no message",
			input: { line: "   ", labels: { app: "api" }, fields: {} },
			expected: {
				message: "",
				extracted: [],
				fields: [],
				labels: [["app", "api"]],
			},
		},
		{
			name: "reads the message and fields of a JSON line in source order",
			input: {
				line: '{"status":"200","msg":"done","level":"info","lvl":"i","detected_level":"info","method":"GET"}',
				labels: { job: "api" },
				fields: {},
			},
			expected: {
				message: "done",
				extracted: [
					["status", "200"],
					["method", "GET"],
				],
				fields: [],
				labels: [["job", "api"]],
			},
		},
		{
			name: "keeps the fields carried beside a JSON line",
			input: {
				line: '{"msg":"login ok","user":"bob"}',
				labels: {},
				fields: { trace_id: "abc", detected_level: "info" },
			},
			expected: {
				message: "login ok",
				extracted: [["user", "bob"]],
				fields: [["trace_id", "abc"]],
				labels: [],
			},
		},
		{
			name: "writes non-string JSON values as JSON without escapes",
			input: {
				line: '{"message":"done","count":3,"ok":true,"none":null,"user":{"id":1,"name":"a b"},"tags":["a"],"quote":"say \\"hi\\""}',
				labels: {},
				fields: {},
			},
			expected: {
				message: "done",
				extracted: [
					["count", "3"],
					["ok", "true"],
					["none", "null"],
					["user", '{"id":1,"name":"a b"}'],
					["tags", '["a"]'],
					["quote", '"say "hi""'],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "prefers msg over message and log",
			input: {
				line: '{"log":"c","message":"b","msg":"a"}',
				labels: {},
				fields: {},
			},
			expected: {
				message: "a",
				extracted: [
					["log", "c"],
					["message", "b"],
				],
				fields: [],
				labels: [],
			},
		},
		{
			name: "takes the log key when no other message key is a string",
			input: {
				line: '{"msg":5,"log":"started"}',
				labels: {},
				fields: {},
			},
			expected: {
				message: "started",
				extracted: [["msg", "5"]],
				fields: [],
				labels: [],
			},
		},
		{
			name: "leaves the message empty for a JSON line without one",
			input: { line: '  {"status":"200"}', labels: {}, fields: {} },
			expected: {
				message: "",
				extracted: [["status", "200"]],
				fields: [],
				labels: [],
			},
		},
		{
			name: "keeps a line that only starts like JSON as plain text",
			input: { line: "{not json", labels: {}, fields: { a: "1" } },
			expected: {
				message: "{not json",
				extracted: [],
				fields: [["a", "1"]],
				labels: [],
			},
		},
		{
			name: "keeps a JSON array line as plain text",
			input: { line: '["a"]', labels: {}, fields: {} },
			expected: {
				message: '["a"]',
				extracted: [],
				fields: [],
				labels: [],
			},
		},
		{
			name: "leaves out a field the line repeats",
			input: {
				line: '{"msg":"order placed","trace_id":"4bf9"}',
				labels: {},
				fields: { trace_id: "4bf9" },
			},
			expected: {
				message: "order placed",
				extracted: [["trace_id", "4bf9"]],
				fields: [],
				labels: [],
			},
		},
		{
			name: "leaves out a field a logfmt line repeats",
			input: {
				line: "msg=ready trace_id=4bf9",
				labels: {},
				fields: { trace_id: "4bf9" },
			},
			expected: {
				message: "ready",
				extracted: [["trace_id", "4bf9"]],
				fields: [],
				labels: [],
			},
		},
		{
			name: "leaves out a field a JSON number repeats",
			input: {
				line: '{"msg":"done","attempt":25}',
				labels: {},
				fields: { attempt: "25" },
			},
			expected: {
				message: "done",
				extracted: [["attempt", "25"]],
				fields: [],
				labels: [],
			},
		},
		{
			name: "keeps a field whose value differs from the line",
			input: {
				line: '{"msg":"order placed","trace_id":"4bf9"}',
				labels: {},
				fields: { trace_id: "other" },
			},
			expected: {
				message: "order placed",
				extracted: [["trace_id", "4bf9"]],
				fields: [["trace_id", "other"]],
				labels: [],
			},
		},
		{
			name: "keeps a wholly invalid logfmt line visible as plain text",
			input: { line: String.raw`component="bad\q"`, labels: {}, fields: {} },
			expected: {
				message: String.raw`component="bad\q"`,
				extracted: [],
				fields: [],
				labels: [],
			},
		},
		{
			name: "keeps rejected message text visible beside accepted fields",
			input: {
				line: "level=info msg=retry=failed component=billing",
				labels: {},
				fields: {},
			},
			expected: {
				message: "msg=retry=failed",
				extracted: [["component", "billing"]],
				fields: [],
				labels: [],
			},
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(
			summarizeLog(makeLog({ id: "l1", ...input }), EXACT_DIALECT),
		).toEqual(expected)
	})

	it("keeps the original message when the dialect reports a logfmt parse failure", ({
		expect,
	}) => {
		const log = makeLog({ id: "strict", line: "msg=partial status=ok" })
		const logfmtParseFailed = vi.fn(() => true)

		expect(
			summarizeLog(log, { ...EXACT_DIALECT, logfmtParseFailed }).message,
		).toBe(log.line)
		expect(logfmtParseFailed).toHaveBeenCalledExactlyOnceWith(log)
	})

	it("keeps the last value of a repeated logfmt key for a source that keeps it", ({
		expect,
	}) => {
		const log = makeLog({
			id: "last",
			line: "component=billing attempt=1 attempt=2 component=",
		})

		expect(
			summarizeLog(log, { ...EXACT_DIALECT, logfmtKeepsLastValue: true })
				.extracted,
		).toEqual([
			["component", '""'],
			["attempt", "2"],
		])
	})

	it("keeps a field that differs from the line's key", ({ expect }) => {
		const log = makeLog({ ...UNPACKED_LOG, fields: { status: "200" } })

		expect(summarizeLog(log, INDEXING_DIALECT).fields).toEqual([
			["status", "200"],
		])
	})
})

describe("extractedFields", () => {
	it("lists every line key, then the parser keys the line does not repeat, keeping the keys of a nested value", ({
		expect,
	}) => {
		expect(
			extractedFields(
				makeLog({
					id: "l1",
					line: '{"msg":"m","n":2,"user":{"id":1}}',
					parsed: { msg: "m", user_id: "1", region: "eu" },
				}),
				EXACT_DIALECT,
			),
		).toEqual([
			{
				key: "msg",
				value: "m",
				display: "m",
				format: LineFormat.JSON,
				nested: false,
				isNull: false,
			},
			{
				key: "n",
				value: "2",
				display: "2",
				format: LineFormat.JSON,
				nested: false,
				isNull: false,
			},
			{
				key: "user",
				value: '{"id":1}',
				display: '{"id":1}',
				format: LineFormat.JSON,
				nested: true,
				isNull: false,
			},
			{
				key: "region",
				value: "eu",
				display: "eu",
				format: null,
				nested: false,
				isNull: false,
			},
			{
				key: "user_id",
				value: "1",
				display: "1",
				format: null,
				nested: false,
				isNull: false,
			},
		])
	})

	it("keeps a JSON number as the line writes it", ({ expect }) => {
		expect(
			extractedFields(
				makeLog({
					id: "l1",
					line: '{"ms":25.0,"id":9007199254740993,"n":{"x":1.50}}',
				}),
				EXACT_DIALECT,
			).map((f) => [f.key, f.value, f.display, f.nested]),
		).toEqual([
			["ms", "25.0", "25.0", false],
			["id", "9007199254740993", "9007199254740993", false],
			["n", '{"x":1.50}', '{"x":1.50}', true],
		])
	})

	it("reads a logfmt line in its own format", ({ expect }) => {
		expect(
			extractedFields(makeLog({ id: "l1", line: 'msg="a b"' }), EXACT_DIALECT),
		).toEqual([
			{
				key: "msg",
				value: "a b",
				display: '"a b"',
				format: LineFormat.Logfmt,
				nested: false,
				isNull: false,
			},
		])
	})

	it("reads logfmt fields before a multiline stack trace without a parser", ({
		expect,
	}) => {
		expect(
			extractedFields(
				makeLog({
					id: "l1",
					line: MULTILINE_LOGFMT,
				}),
				EXACT_DIALECT,
			),
		).toEqual([
			{
				key: "level",
				value: "error",
				display: "error",
				format: LineFormat.Logfmt,
				nested: false,
				isNull: false,
			},
			{
				key: "msg",
				value: "charge failed",
				display: '"charge failed"',
				format: LineFormat.Logfmt,
				nested: false,
				isNull: false,
			},
			{
				key: "provider",
				value: "cardsim",
				display: "cardsim",
				format: LineFormat.Logfmt,
				nested: false,
				isNull: false,
			},
			{
				key: "duration_ms",
				value: "3687",
				display: "3687",
				format: LineFormat.Logfmt,
				nested: false,
				isNull: false,
			},
		])
	})

	it.for([
		{
			name: "skips an invalid bare value before choosing a duplicate",
			line: "component=bad=value component=billing",
			parsed: undefined,
			expected: [["component", "billing"]],
		},
		{
			name: "skips an invalid quoted escape before choosing a duplicate",
			line: String.raw`component="bad\q" component=billing`,
			parsed: undefined,
			expected: [["component", "billing"]],
		},
		{
			name: "keeps an empty first value retained by the source parser",
			line: 'component="" component=billing component=""',
			parsed: { component: "" },
			expected: [["component", ""]],
		},
		{
			name: "keeps the first non-empty value without keep-empty",
			line: 'component="" component=billing component=other',
			parsed: { component: "billing" },
			expected: [["component", "billing"]],
		},
	])("$name", ({ line, parsed, expected }, { expect }) => {
		const log = makeLog({ id: "duplicate", line, parsed })

		expect(
			extractedFields(log, EXACT_DIALECT).map((f) => [f.key, f.value]),
		).toEqual(expected)
	})

	it("uses the source's empty value when the dialect renames the line key", ({
		expect,
	}) => {
		const log = makeLog({
			id: "clashing-empty",
			line: 'component="" component=billing',
			parsed: { renamed: "" },
		})

		const lineKeyName = vi.fn(() => "renamed")
		const fields = extractedFields(log, { ...EXACT_DIALECT, lineKeyName })

		expect(fields[0]).toMatchObject({ key: "component", value: "" })
		expect(lineKeyName).toHaveBeenCalledExactlyOnceWith("component", log)
	})

	it("extracts no fields from a wholly invalid logfmt line", ({ expect }) => {
		const log = makeLog({ id: "invalid", line: String.raw`component="bad\q"` })

		expect(extractedFields(log, EXACT_DIALECT)).toEqual([])
	})

	it("keeps only source fields when the dialect reports a logfmt parse failure", ({
		expect,
	}) => {
		const log = makeLog({
			id: "strict",
			line: "service=api component=bad=value component=billing",
			parsed: { service: "api" },
		})
		const logfmtParseFailed = vi.fn(() => true)
		const decodeLogfmtValue = vi.fn()
		const fields = extractedFields(log, {
			...EXACT_DIALECT,
			logfmtParseFailed,
			decodeLogfmtValue,
		})

		expect(
			fields.map((field) => [field.key, field.value, field.format]),
		).toEqual([["service", "api", null]])
		expect(logfmtParseFailed).toHaveBeenCalledExactlyOnceWith(log)
		expect(decodeLogfmtValue).not.toHaveBeenCalled()
	})

	it("lists a key that repeats a stored field once, as that field, for a source that indexes every field", ({
		expect,
	}) => {
		expect(
			extractedFields(
				makeLog({ ...UNPACKED_LOG, parsed: { "user.id": "1" } }),
				INDEXING_DIALECT,
			).map((f) => [f.key, f.value, f.format]),
		).toEqual([
			["msg", "m", LineFormat.JSON],
			["user", '{"id":1}', LineFormat.JSON],
			["user.id", "1", null],
		])
	})
})

describe("carriedFields", () => {
	it("lists every field by key", ({ expect }) => {
		expect(carriedFields(makeLog(UNPACKED_LOG))).toEqual([
			["region", "eu"],
			["status", "500"],
			["user.id", "1"],
		])
	})
})

describe("displayValue", () => {
	it.for([
		{ input: "GET", expected: "GET" },
		{ input: "a=b", expected: "a=b" },
		{ input: "", expected: '""' },
		{ input: "two words", expected: '"two words"' },
		{ input: "tab\there", expected: '"tab\there"' },
		{ input: 'say "hi"', expected: '"say "hi""' },
		{ input: 'a"b', expected: 'a"b' },
	])("writes $input as $expected", ({ input, expected }, { expect }) => {
		expect(displayValue(input)).toBe(expected)
	})
})

describe("highlightParts", () => {
	it.for([
		{
			name: "returns the whole text unmarked for an empty search",
			input: { text: "Timeout", terms: [] },
			expected: [{ text: "Timeout", match: false }],
		},
		{
			name: "returns the whole text unmarked for blank terms",
			input: { text: "Timeout", terms: ["  ", ""] },
			expected: [{ text: "Timeout", match: false }],
		},
		{
			name: "returns the whole text unmarked when nothing matches",
			input: { text: "Timeout", terms: ["error"] },
			expected: [{ text: "Timeout", match: false }],
		},
		{
			name: "marks a match in the middle in any case",
			input: { text: "read TIMEOUT now", terms: [" timeout "] },
			expected: [
				{ text: "read ", match: false },
				{ text: "TIMEOUT", match: true },
				{ text: " now", match: false },
			],
		},
		{
			name: "marks matches at both ends and repeated ones",
			input: { text: "abXabab", terms: ["ab"] },
			expected: [
				{ text: "ab", match: true },
				{ text: "X", match: false },
				{ text: "abab", match: true },
			],
		},
		{
			name: "marks overlapping matches",
			input: { text: "aaa", terms: ["aa"] },
			expected: [{ text: "aaa", match: true }],
		},
		{
			name: "matches lowercase Greek terms with final sigma",
			input: { text: "ΟΔΟΣ", terms: ["οδος"] },
			expected: [{ text: "ΟΔΟΣ", match: true }],
		},
		{
			name: "matches uppercase Greek terms with final sigma",
			input: { text: "ΟΔΟΣ", terms: ["ΟΔΟΣ"] },
			expected: [{ text: "ΟΔΟΣ", match: true }],
		},
		{
			name: "keeps the text when case conversion spans overlap",
			input: { text: "İ i \u0307", terms: ["i", "\u0307"] },
			expected: [
				{ text: "İ", match: true },
				{ text: " ", match: false },
				{ text: "i", match: true },
				{ text: " ", match: false },
				{ text: "\u0307", match: true },
			],
		},
		{
			name: "marks every term on its own",
			input: { text: "request /api/users", terms: ["reque", "users"] },
			expected: [
				{ text: "reque", match: true },
				{ text: "st /api/", match: false },
				{ text: "users", match: true },
			],
		},
		{
			name: "marks the longer of two terms that match at one place",
			input: { text: "user users", terms: ["user", "users"] },
			expected: [
				{ text: "user", match: true },
				{ text: " ", match: false },
				{ text: "users", match: true },
			],
		},
	])("$name", ({ input, expected }, { expect }) => {
		const parts = highlightParts(input.text, input.terms)

		expect(parts).toEqual(expected)
		expect(parts.map(({ text }) => text).join("")).toBe(input.text)
	})
})

describe("mergeQueryLogs", () => {
	it.for([
		{
			name: "returns nothing without queries",
			input: () => [],
			expected: [],
		},
		{
			name: "orders one query's lines newest first",
			input: () => [
				{
					logs: [line("a", "12:00:00.1Z"), line("b", "12:00:00.3Z")],
					hasMore: false,
				},
			],
			expected: ["b", "a"],
		},
		{
			name: "interleaves queries by their nanosecond times",
			input: () => [
				{
					logs: [
						line("a3", "12:00:00.000000003Z"),
						line("a1", "12:00:00.000000001Z"),
					],
					hasMore: false,
				},
				{ logs: [line("b2", "12:00:00.000000002Z")], hasMore: false },
			],
			expected: ["a3", "b2", "a1"],
		},
		{
			name: "shows a line two queries matched once",
			input: () => [
				{
					logs: [line("a", "12:00:02Z"), line("s", "12:00:01Z")],
					hasMore: false,
				},
				{ logs: [line("s", "12:00:01Z")], hasMore: false },
			],
			expected: ["a", "s"],
		},
		{
			name: "hides lines older than where a query with more to load stopped",
			input: () => [
				{
					logs: [line("a1", "12:00:05Z"), line("a2", "12:00:01Z")],
					hasMore: false,
				},
				{
					logs: [line("b1", "12:00:04Z"), line("b2", "12:00:03Z")],
					hasMore: true,
				},
			],
			expected: ["a1", "b1", "b2"],
		},
		{
			name: "stops at the newest point among queries with more to load",
			input: () => [
				{
					logs: [line("a1", "12:00:05Z"), line("a2", "12:00:02Z")],
					hasMore: true,
				},
				{
					logs: [line("b1", "12:00:04Z"), line("b2", "12:00:01Z")],
					hasMore: true,
				},
			],
			expected: ["a1", "b1", "a2"],
		},
		{
			name: "hides lines newer than where a query with lines before its loaded ones starts",
			input: () => [
				{
					logs: [line("a1", "12:00:05Z"), line("a2", "12:00:01Z")],
					hasMore: false,
				},
				{
					logs: [line("b1", "12:00:04Z"), line("b2", "12:00:02Z")],
					hasMore: false,
					hasPrevious: true,
				},
			],
			expected: ["b1", "b2", "a2"],
		},
		{
			name: "starts at the oldest point among queries with lines before their loaded ones",
			input: () => [
				{
					logs: [line("a1", "12:00:05Z"), line("a2", "12:00:02Z")],
					hasMore: false,
					hasPrevious: true,
				},
				{
					logs: [line("b1", "12:00:04Z"), line("b2", "12:00:01Z")],
					hasMore: false,
					hasPrevious: true,
				},
			],
			expected: ["b1", "a2", "b2"],
		},
		{
			name: "ignores a query with more to load but no lines",
			input: () => [
				{
					logs: [line("a", "12:00:02Z"), line("b", "12:00:01Z")],
					hasMore: false,
				},
				{ logs: [], hasMore: true },
			],
			expected: ["a", "b"],
		},
		{
			name: "keeps the source order of lines sharing a time",
			input: () => [
				{
					logs: [line("a", "12:00:01Z"), line("b", "12:00:01Z")],
					hasMore: false,
				},
				{ logs: [line("c", "12:00:01Z")], hasMore: false },
			],
			expected: ["a", "b", "c"],
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(mergeQueryLogs(input(), LogOrder.Desc).map((l) => l.id)).toEqual(
			expected,
		)
	})

	it.for([
		{
			name: "orders one oldest-first query's lines oldest first",
			input: () => [
				{
					logs: [line("b", "12:00:00.3Z"), line("a", "12:00:00.1Z")],
					hasMore: false,
				},
			],
			expected: ["a", "b"],
		},
		{
			name: "hides lines newer than where an oldest-first query with more to load stopped",
			input: () => [
				{
					logs: [line("a1", "12:00:01Z"), line("a2", "12:00:05Z")],
					hasMore: false,
				},
				{
					logs: [line("b1", "12:00:02Z"), line("b2", "12:00:03Z")],
					hasMore: true,
				},
			],
			expected: ["a1", "b1", "b2"],
		},
		{
			name: "hides lines older than where an oldest-first query with lines before its loaded ones starts",
			input: () => [
				{
					logs: [line("a1", "12:00:01Z"), line("a2", "12:00:05Z")],
					hasMore: false,
				},
				{
					logs: [line("b1", "12:00:02Z"), line("b2", "12:00:03Z")],
					hasMore: false,
					hasPrevious: true,
				},
			],
			expected: ["b1", "b2", "a2"],
		},
		{
			name: "stops at the oldest point among oldest-first queries with more to load",
			input: () => [
				{
					logs: [line("a1", "12:00:01Z"), line("a2", "12:00:04Z")],
					hasMore: true,
				},
				{
					logs: [line("b1", "12:00:02Z"), line("b2", "12:00:05Z")],
					hasMore: true,
				},
			],
			expected: ["a1", "b1", "a2"],
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(mergeQueryLogs(input(), LogOrder.Asc).map((l) => l.id)).toEqual(
			expected,
		)
	})
})

describe("mergeBounds", () => {
	it.for([
		{
			name: "has no bounds when no query has lines left",
			order: LogOrder.Desc,
			input: () => [{ logs: [line("a", "12:00:01Z")], hasMore: false }],
			expected: { frontier: null, top: null },
		},
		{
			name: "stops at the newest last line of the queries with more, newest first",
			order: LogOrder.Desc,
			input: () => [
				{
					logs: [line("a2", "12:00:04Z"), line("a1", "12:00:01Z")],
					hasMore: true,
				},
				{
					logs: [line("b2", "12:00:05Z"), line("b1", "12:00:02Z")],
					hasMore: true,
				},
				{ logs: [line("c1", "12:00:03Z")], hasMore: false },
			],
			expected: {
				frontier: NOON_MILLIS * 1_000_000n + 2_000_000_000n,
				top: null,
			},
		},
		{
			name: "stops at the oldest last line of the queries with more, oldest first",
			order: LogOrder.Asc,
			input: () => [
				{
					logs: [line("a1", "12:00:01Z"), line("a2", "12:00:04Z")],
					hasMore: true,
				},
				{
					logs: [line("b1", "12:00:02Z"), line("b2", "12:00:05Z")],
					hasMore: true,
				},
			],
			expected: {
				frontier: NOON_MILLIS * 1_000_000n + 4_000_000_000n,
				top: null,
			},
		},
		{
			name: "starts at the oldest first line of the queries with lines before, newest first",
			order: LogOrder.Desc,
			input: () => [
				{
					logs: [line("a2", "12:00:04Z")],
					hasMore: false,
					hasPrevious: true,
				},
				{
					logs: [line("b2", "12:00:05Z")],
					hasMore: false,
					hasPrevious: true,
				},
			],
			expected: {
				frontier: null,
				top: NOON_MILLIS * 1_000_000n + 4_000_000_000n,
			},
		},
	])("$name", ({ order, input, expected }, { expect }) => {
		expect(mergeBounds(input(), order)).toEqual(expected)
	})
})

describe("pastIn", () => {
	it.for([
		{
			name: "newest first, an older time is past",
			order: LogOrder.Desc,
			input: [1n, 2n],
			expected: true,
		},
		{
			name: "newest first, a newer time is not past",
			order: LogOrder.Desc,
			input: [2n, 1n],
			expected: false,
		},
		{
			name: "oldest first, a newer time is past",
			order: LogOrder.Asc,
			input: [2n, 1n],
			expected: true,
		},
		{
			name: "oldest first, an equal time is not past",
			order: LogOrder.Asc,
			input: [1n, 1n],
			expected: false,
		},
	])("$name", ({ order, input, expected }, { expect }) => {
		const [a = 0n, b = 0n] = input

		expect(pastIn(order)(a, b)).toBe(expected)
	})
})

describe("timeNanos", () => {
	it.for([
		{
			input: "2026-01-01T12:00:00.825596924Z",
			expected: NOON_MILLIS * 1_000_000n + 825_596_924n,
		},
		{
			input: "2026-01-01T12:00:00.5Z",
			expected: NOON_MILLIS * 1_000_000n + 500_000_000n,
		},
		{
			input: "2026-01-01T12:00:00.1234567891Z",
			expected: NOON_MILLIS * 1_000_000n + 123_456_789n,
		},
		{ input: "2026-01-01T12:00:00Z", expected: NOON_MILLIS * 1_000_000n },
		{
			input: "2026-01-01T14:00:00.000000007+02:00",
			expected: NOON_MILLIS * 1_000_000n + 7n,
		},
		{ input: "not a time", expected: 0n },
	])("reads $input", ({ input, expected }, { expect }) => {
		expect(timeNanos(input)).toBe(expected)
	})
})

describe("sortedEntries", () => {
	it.for<{
		name: string
		input: Record<string, string>
		expected: KeyValue[]
	}>([
		{ name: "returns nothing for an empty record", input: {}, expected: [] },
		{
			name: "lists the pairs by key",
			input: { job: "api", env: "prod", app: "web" },
			expected: [
				["app", "web"],
				["env", "prod"],
				["job", "api"],
			],
		},
	])("$name", ({ input, expected }, { expect }) => {
		expect(sortedEntries(input)).toEqual(expected)
	})
})

describe("sameValue", () => {
	it.for<{ name: string; text: string; lineValue: unknown; expected: boolean }>(
		[
			{
				name: "is true for the same text",
				text: "ok",
				lineValue: "ok",
				expected: true,
			},
			{
				name: "is false for text that only reads as the same number",
				text: "25",
				lineValue: "25.0",
				expected: false,
			},
			{
				name: "is true for a number written another way",
				text: "2.50e1",
				lineValue: RAW_25,
				expected: true,
			},
			{
				name: "is true for a number an engine without source text read",
				text: "25.0",
				lineValue: 25,
				expected: true,
			},
			{
				name: "is true for zero written with a fraction",
				text: "0.0",
				lineValue: 0,
				expected: true,
			},
			{
				name: "is false for another number",
				text: "26",
				lineValue: RAW_25,
				expected: false,
			},
			{
				name: "is false for text that is not a number",
				text: "many",
				lineValue: RAW_25,
				expected: false,
			},
			{
				name: "is true for a boolean",
				text: "true",
				lineValue: true,
				expected: true,
			},
			{
				name: "is true for a list written without spaces",
				text: '["a","b"]',
				lineValue: ["a", "b"],
				expected: true,
			},
		],
	)("$name", ({ text, lineValue, expected }, { expect }) => {
		expect(sameValue(text, lineValue)).toBe(expected)
	})
})

function makeLog(overrides: Partial<Log> & { id: string }): Log {
	return {
		time: "2026-01-01T12:00:00Z",
		level: LogLevel.Info,
		line: "",
		labels: {},
		fields: {},
		...overrides,
	}
}

function line(id: string, clock: string): Log {
	return makeLog({ id, time: `2026-01-01T${clock}` })
}

function decodeLogfmtValue(raw: string): string | null {
	if (!raw.startsWith('"')) {
		return raw.includes("=") ? null : raw
	}

	try {
		return String(JSON.parse(raw))
	} catch {
		return null
	}
}
