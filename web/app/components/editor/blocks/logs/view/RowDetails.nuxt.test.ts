import { mountSuspended } from "@nuxt/test-utils/runtime"
import { flushPromises, type VueWrapper } from "@vue/test-utils"
import { describe, it, vi } from "vitest"
import RowDetails from "./RowDetails.vue"
import { LineFormat, type LogDialect } from "../dialect"
import { lokiDialect } from "../loki"
import { openSearchDialect } from "../opensearch"
import { victoriaLogsDialect } from "../victorialogs"
import {
	findButtonByText,
	mountUnderTooltipProvider,
	openTooltipText,
	t,
} from "~/components/test-helpers"

// the clipboard is a browser-wide object, so these tests cannot interleave
describe("<RowDetails>", { concurrent: false }, () => {
	it("shows the raw line, then the origin, metadata and content fields", async ({
		expect,
	}) => {
		const wrapper = await mountDetails(makeLog())

		expect(sectionHeadings(wrapper)).toEqual([
			t("editor.logs.view.line-heading"),
			t("editor.logs.view.origin-heading"),
			t("editor.logs.view.metadata-heading"),
			t("editor.logs.view.content-heading"),
		])
		expect(wrapper.get(".whitespace-pre-wrap > span").text()).toBe(
			'level=info msg="deploy finished"',
		)
	})

	it("leaves out the origin fields for a source without labels", async ({
		expect,
	}) => {
		const wrapper = await mountUnderTooltipProvider(RowDetails, {
			props: {
				log: makeLog(),
				dialect: openSearchDialect,
				lineFilterFormats: Object.values(LineFormat),
			},
		})

		expect(sectionHeadings(wrapper)).toEqual([
			t("editor.logs.view.line-heading"),
			t("editor.logs.view.metadata-heading"),
			t("editor.logs.view.content-heading"),
		])
	})

	it("lists each kind of field in its own table, by key", async ({
		expect,
	}) => {
		const wrapper = await mountDetails(makeLog())

		expect(tableRows(wrapper)).toEqual([
			[
				["env", "prod"],
				["job", "api"],
			],
			[["trace_id", "abc"]],
			[
				["level", "info"],
				["msg", "deploy finished"],
			],
		])
	})

	it("lists the keys a victorialogs query unpacked from the line once, as content", async ({
		expect,
	}) => {
		// the nested value's row explains in a tooltip why it has no filter
		const wrapper = await mountUnderTooltipProvider(RowDetails, {
			props: {
				log: makeLog({
					line: '{"msg":"m","status":500,"user":{"id":7}}',
					fields: { trace_id: "abc" },
					parsed: { status: "500", "user.id": "7" },
					storedFieldsOnly: true,
				}),
				dialect: victoriaLogsDialect,
				lineFilterFormats: Object.values(LineFormat),
			},
		})

		expect(tableRows(wrapper).slice(1)).toEqual([
			[["trace_id", "abc"]],
			[
				["msg", "m"],
				["status", "500"],
				["user", '{"id":7}'],
				["user.id", "7"],
			],
		])
	})

	it("describes each table in a note that narrow blocks hide", async ({
		expect,
	}) => {
		const wrapper = await mountDetails(makeLog())
		const notes = wrapper.findAll("h4 + span")

		expect(notes.map((note) => note.text())).toEqual([
			t("editor.logs.view.origin-description"),
			t("editor.logs.view.metadata-description"),
			t("editor.logs.view.content-description"),
		])
		expect(notes.every((note) => note.classes().includes("hidden"))).toBe(true)
	})

	it.for([
		{
			name: "the source told the stored fields apart",
			storedFieldsOnly: true,
			expected: "editor.logs.view.metadata-description-indexed",
		},
		{
			name: "the source could not tell them apart",
			storedFieldsOnly: false,
			expected: "editor.logs.view.metadata-description-indexed-if-sent",
		},
	])(
		"calls the metadata indexed when $name",
		async ({ storedFieldsOnly, expected }, { expect }) => {
			const wrapper = await mountDetails(
				makeLog({ storedFieldsOnly }),
				victoriaLogsDialect,
			)
			const notes = wrapper.findAll("h4 + span")

			expect(notes.map((note) => note.text())).toEqual([
				t("editor.logs.view.origin-description"),
				t(expected),
				t("editor.logs.view.content-description"),
			])
		},
	)

	it("lists the fields a query pipe wrote as content, filtered as fields", async ({
		expect,
	}) => {
		const wrapper = await mountDetails(
			makeLog({
				line: '10.0.0.1 "GET /a"',
				labels: {},
				fields: { host: "gw-1" },
				parsed: { ip: "10.0.0.1" },
				storedFieldsOnly: true,
			}),
			victoriaLogsDialect,
		)
		await findButtonByText(
			wrapper,
			t("editor.logs.view.include-value", { key: "ip" }),
		).trigger("click")

		expect(tableRows(wrapper).slice(1)).toEqual([
			[["host", "gw-1"]],
			[["ip", "10.0.0.1"]],
		])
		expect(wrapper.emitted("filter")).toEqual([
			[{ key: "ip", value: "10.0.0.1", indexed: false, exclude: false }],
		])
	})

	it("says none in a table without entries", async ({ expect }) => {
		const wrapper = await mountDetails(
			makeLog({ line: "GET /cart", parsed: undefined, labels: {}, fields: {} }),
		)

		expect(wrapper.findAll(".divide-y").map((table) => table.text())).toEqual([
			t("editor.logs.view.section-empty"),
			t("editor.logs.view.section-empty"),
			t("editor.logs.view.section-empty"),
		])
	})

	it("says none for a line of only white space", async ({ expect }) => {
		const wrapper = await mountDetails(makeLog({ line: "  " }))

		expect(wrapper.get(".whitespace-pre-wrap > span").text()).toBe(
			t("editor.logs.view.section-empty"),
		)
	})

	it.for([
		{
			name: "passes on an origin field filter",
			input: { key: "job", log: {} },
			expected: { key: "job", value: "api", indexed: true },
		},
		{
			name: "passes on a metadata field filter",
			input: { key: "trace_id", log: {} },
			expected: { key: "trace_id", value: "abc", indexed: false },
		},
		{
			name: "passes on a filter for a key the query's parser added",
			input: {
				key: "region",
				log: { line: "GET /cart", parsed: { region: "eu" } },
			},
			expected: { key: "region", value: "eu", indexed: false },
		},
		{
			name: "passes on a filter for a line key with the parser it needs",
			input: { key: "msg", log: {} },
			expected: {
				key: "msg",
				value: "deploy finished",
				indexed: false,
				format: LineFormat.Logfmt,
			},
		},
		{
			name: "names a line key the way Loki does",
			input: {
				key: "job",
				log: { line: '{"job":"x"}', parsed: undefined },
			},
			expected: {
				key: "job_extracted",
				value: "x",
				indexed: false,
				format: LineFormat.JSON,
			},
		},
	])("$name", async ({ input, expected }, { expect }) => {
		const wrapper = await mountDetails(makeLog(input.log))

		// a line key can share its name with a label, so the button is the
		// last of its name, in the extracted table
		const buttons = wrapper
			.findAll("button")
			.filter(
				(b) =>
					b.text() === t("editor.logs.view.exclude-value", { key: input.key }),
			)
		await buttons.at(-1)?.trigger("click")

		expect(wrapper.emitted("filter")).toEqual([
			[{ ...expected, exclude: true }],
		])
	})

	it.for(
		[
			{
				name: "first duplicate",
				line: "component=billing component=stripe-client",
				parsed: undefined,
				value: "billing",
			},
			{
				name: "first non-empty duplicate",
				line: 'component="" component=billing component=other',
				parsed: undefined,
				value: "billing",
			},
			{
				name: "keep-empty duplicate",
				line: 'component="" component=billing',
				parsed: { component: "" },
				value: "",
			},
			{
				name: "invalid bare duplicate",
				line: "component=bad=value component=billing",
				parsed: undefined,
				value: "billing",
			},
			{
				name: "invalid quoted duplicate",
				line: String.raw`component="bad\q" component=billing`,
				parsed: undefined,
				value: "billing",
			},
			{
				name: "escaped apostrophe",
				line: String.raw`component="a\'b" component=other`,
				parsed: undefined,
				value: "a'b",
			},
		].flatMap((input) => [
			{ ...input, exclude: false },
			{ ...input, exclude: true },
		]),
	)(
		"filters the $name value with exclude=$exclude",
		async ({ line, parsed, value, exclude }, { expect }) => {
			const wrapper = await mountDetails(
				makeLog({ line, parsed, labels: {}, fields: {} }),
			)
			const action = exclude ? "exclude-value" : "include-value"
			const button = wrapper
				.findAll("button")
				.find(
					(b) =>
						b.text() === t(`editor.logs.view.${action}`, { key: "component" }),
				)

			expect(tableRows(wrapper).at(-1)).toEqual([["component", value]])
			expect(button).toBeDefined()
			await button?.trigger("click")

			expect(wrapper.emitted("filter")).toEqual([
				[
					{
						key: "component",
						value,
						exclude,
						indexed: false,
						format: LineFormat.Logfmt,
					},
				],
			])
		},
	)

	it.for([
		{
			name: "turns off the filter of a line key the query cannot filter",
			input: { log: {}, formats: [LineFormat.JSON], dialect: lokiDialect },
			expected: "editor.logs.view.filter-query-blocked",
		},
		{
			name: "turns off the filter of a nested line value",
			input: {
				log: { line: '{"user":{"id":1}}', parsed: undefined },
				formats: [LineFormat.JSON],
				dialect: lokiDialect,
			},
			expected: "editor.logs.view.filter-nested",
		},
		{
			name: "turns off the filter of a null line value",
			input: {
				log: { line: '{"status":null}', parsed: undefined },
				formats: [LineFormat.JSON],
				dialect: lokiDialect,
			},
			expected: "editor.logs.view.filter-null",
		},
		{
			name: "turns off the filter of a line key the source reads differently",
			input: {
				log: { line: ' {"status":200}', fields: {}, parsed: undefined },
				formats: [LineFormat.JSON],
				dialect: victoriaLogsDialect,
			},
			expected: "editor.logs.view.filter-line-value-differs",
		},
		{
			name: "turns off the filter of a line key the source does not index",
			input: {
				log: { line: '{"status":200}', fields: {}, parsed: undefined },
				formats: [LineFormat.JSON],
				dialect: openSearchDialect,
			},
			expected: "editor.logs.view.filter-line-unindexed",
		},
	])("$name", async ({ input, expected }, { expect }) => {
		const wrapper = await mountUnderTooltipProvider(RowDetails, {
			props: {
				log: makeLog(input.log),
				dialect: input.dialect,
				lineFilterFormats: input.formats,
			},
		})
		const trigger = wrapper.get(".divide-y [data-slot='tooltip-trigger']")

		expect(
			trigger
				.findAll("button")
				.every((b) => b.attributes("disabled") !== undefined),
		).toBe(true)

		await trigger.trigger("focus")
		await flushPromises()

		expect(openTooltipText(wrapper)).toBe(t(expected))
	})

	it("lists a stored field that repeats a line key once, as metadata", async ({
		expect,
	}) => {
		const wrapper = await mountSuspended(RowDetails, {
			props: {
				log: makeLog({
					line: '{"level":"error","path":"/a"}',
					labels: {},
					fields: { level: "error" },
					parsed: undefined,
				}),
				dialect: victoriaLogsDialect,
				lineFilterFormats: Object.values(LineFormat),
			},
		})
		await findButtonByText(
			wrapper,
			t("editor.logs.view.include-value", { key: "level" }),
		).trigger("click")

		expect(tableRows(wrapper).slice(1)).toEqual([
			[["level", "error"]],
			[["path", "/a"]],
		])
		expect(wrapper.emitted("filter")).toEqual([
			[{ key: "level", value: "error", indexed: false, exclude: false }],
		])
	})

	it("keeps a line key whose stored field holds another value", async ({
		expect,
	}) => {
		const wrapper = await mountSuspended(RowDetails, {
			props: {
				log: makeLog({
					line: '{"status":200}',
					labels: {},
					fields: { status: "500" },
					parsed: undefined,
				}),
				dialect: victoriaLogsDialect,
				lineFilterFormats: Object.values(LineFormat),
			},
		})

		expect(tableRows(wrapper).slice(1)).toEqual([
			[["status", "500"]],
			[["status", "200"]],
		])
	})

	it("copies the raw line and says so", async ({ expect }) => {
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue(undefined)
		const wrapper = await mountDetails(makeLog())

		await findButtonByText(wrapper, t("editor.logs.view.copy-line")).trigger(
			"click",
		)
		await flushPromises()

		expect(writeText).toHaveBeenCalledTimes(1)
		expect(writeText).toHaveBeenCalledWith('level=info msg="deploy finished"')
		expect(copyButton(wrapper).text()).toBe(t("editor.logs.view.line-copied"))
	})
	it("highlights content keys and values on Loki without highlighting origin or metadata", async ({
		expect,
	}) => {
		const wrapper = await mountDetails(
			makeLog({
				line: 'level=info msg="deploy finished"',
				labels: { job: "api", env: "prod" },
				fields: { trace_id: "api-123" },
				parsed: { msg: "deploy finished", level: "info", api: "ok" },
			}),
			lokiDialect,
			"api",
		)
		const tables = wrapper.findAll(".divide-y")
		const originTable = tables[0]
		const metadataTable = tables[1]
		const contentTable = tables[2]

		expect(originTable?.findAll("mark").length ?? 0).toBe(0)
		expect(metadataTable?.findAll("mark").length ?? 0).toBe(0)
		expect(contentTable?.findAll("mark").length ?? 0).toBeGreaterThan(0)
	})

	it("highlights origin, metadata, and content values plus content keys on VictoriaLogs", async ({
		expect,
	}) => {
		const wrapper = await mountDetails(
			makeLog({
				line: 'level=info msg="deploy finished"',
				labels: { job: "api", env: "prod" },
				fields: { trace_id: "abc", host: "api-1" },
				parsed: { msg: "deploy finished", level: "info", api_key: "secret" },
				storedFieldsOnly: true,
			}),
			victoriaLogsDialect,
			"api",
		)
		const tables = wrapper.findAll(".divide-y")
		const originTable = tables[0]
		const metadataTable = tables[1]
		const contentTable = tables[2]

		expect(originTable?.findAll("mark").length ?? 0).toBeGreaterThan(0)
		expect(metadataTable?.findAll("mark").length ?? 0).toBeGreaterThan(0)
		expect(contentTable?.findAll("mark").length ?? 0).toBeGreaterThan(0)
	})
})

function makeLog(overrides: Partial<Log> = {}): Log {
	return {
		id: "l1",
		time: "2026-01-01T12:00:00Z",
		level: LogLevel.Info,
		line: 'level=info msg="deploy finished"',
		labels: { job: "api", env: "prod" },
		fields: { trace_id: "abc" },
		parsed: { msg: "deploy finished", level: "info" },
		...overrides,
	}
}

// every line format can be filtered, so no row needs a tooltip provider
function mountDetails(
	log: Log,
	dialect: LogDialect = lokiDialect,
	search?: string,
) {
	return mountSuspended(RowDetails, {
		props: {
			log,
			dialect,
			lineFilterFormats: Object.values(LineFormat),
			search,
		},
	})
}

function sectionHeadings(wrapper: VueWrapper): string[] {
	return wrapper.findAll("h4").map((h) => h.text())
}

// each table's rows as key and value pairs
function tableRows(wrapper: VueWrapper): string[][][] {
	return wrapper
		.findAll(".divide-y")
		.map((table) =>
			table
				.findAll(":scope > div")
				.map((row) => row.findAll(".truncate").map((cell) => cell.text())),
		)
}

function copyButton(wrapper: VueWrapper) {
	return wrapper.get("section button")
}
