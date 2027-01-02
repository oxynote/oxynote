import type { VueWrapper } from "@vue/test-utils"
import { describe, it } from "vitest"
import FieldTable from "./FieldTable.vue"
import { LineFormat } from "../dialect"
import type { FieldRow } from "../rows"
import {
	findButtonByText,
	mountUnderTooltipProvider,
	t,
} from "~/components/test-helpers"

const ENTRIES: FieldRow[] = [
	{
		key: "env",
		value: "prod",
		filter: { key: "env", value: "prod", indexed: true },
	},
	{
		key: "http.status",
		value: "500",
		filter: {
			key: "http_status",
			value: "500",
			indexed: false,
			format: LineFormat.JSON,
		},
	},
	{
		key: "user",
		value: '{"id":1}',
		filter: null,
		disabledReason: "nested",
	},
]

describe("<FieldTable>", () => {
	it("shows a row per entry with its key and value", async ({ expect }) => {
		const wrapper = await mountTable({ entries: ENTRIES })

		expect(rows(wrapper)).toEqual([
			["env", "prod"],
			["http.status", "500"],
			["user", '{"id":1}'],
		])
	})

	it("says none without entries", async ({ expect }) => {
		const wrapper = await mountTable({ entries: [] })

		expect(wrapper.get(".divide-y").text()).toBe(
			t("editor.logs.view.section-empty"),
		)
		expect(wrapper.findAll("button")).toHaveLength(0)
	})

	it("widens the key column once the view has room", async ({ expect }) => {
		const wrapper = await mountTable({ entries: ENTRIES })

		const keyCell = wrapper.get(".divide-y > div > div").classes()
		expect(keyCell).toContain("w-31")
		expect(keyCell).toContain("@xl:w-44")
	})

	it.for([
		{ label: "include-value", exclude: false },
		{ label: "exclude-value", exclude: true },
	])(
		"asks for its row's filter from the $label button",
		async ({ label, exclude }, { expect }) => {
			const wrapper = await mountTable({ entries: ENTRIES })

			await findButtonByText(
				wrapper,
				t(`editor.logs.view.${label}`, { key: "http.status" }),
			).trigger("click")

			expect(wrapper.emitted("filter")).toBeUndefined()
			expect(table(wrapper).emitted("filter")).toEqual([
				[
					{
						key: "http_status",
						value: "500",
						indexed: false,
						format: LineFormat.JSON,
						exclude,
					},
				],
			])
		},
	)

	it("turns off the buttons of a row without a filter and explains why", async ({
		expect,
	}) => {
		const wrapper = await mountTable({ entries: ENTRIES })
		const userRow = wrapper.findAll(".divide-y > div").at(2)
		const buttons = userRow?.findAll("button") ?? []

		expect(buttons).toHaveLength(2)
		expect(buttons.every((b) => b.attributes("disabled") !== undefined)).toBe(
			true,
		)
		expect(wrapper.findAll("[data-slot='tooltip-trigger']")).toHaveLength(1)
		expect(userRow?.find("[data-slot='tooltip-trigger']").exists()).toBe(true)

		await buttons[0]?.trigger("click")

		expect(table(wrapper).emitted("filter")).toBeUndefined()
	})

	it("highlights matching keys only when highlightKeys is true", async ({
		expect,
	}) => {
		const wrapper = await mountTable({
			entries: [
				{
					key: "trace_id",
					value: "abc123",
					filter: { key: "trace_id", value: "abc123", indexed: false },
				},
				{
					key: "status",
					value: "trace_ok",
					filter: { key: "status", value: "trace_ok", indexed: false },
				},
			],
			terms: ["trace"],
			highlightKeys: true,
		})

		const rows = wrapper.findAll(".divide-y > div")
		const firstRowKeyHighlights = rows[0]
			?.findAll(".truncate")[0]
			?.findAll("mark, [data-highlighted]")
		const secondRowKeyHighlights = rows[1]
			?.findAll(".truncate")[0]
			?.findAll("mark, [data-highlighted]")
		const secondRowValueHighlights = rows[1]
			?.findAll(".truncate")[1]
			?.findAll("mark, [data-highlighted]")

		expect(firstRowKeyHighlights?.length ?? 0).toBeGreaterThan(0)
		expect(secondRowKeyHighlights?.length ?? 0).toBe(0)
		expect(secondRowValueHighlights?.length ?? 0).toBeGreaterThan(0)
	})

	it("does not highlight keys when highlightKeys is omitted or false", async ({
		expect,
	}) => {
		const wrapper = await mountTable({
			entries: [
				{
					key: "trace_id",
					value: "trace_val",
					filter: { key: "trace_id", value: "trace_val", indexed: false },
				},
			],
			terms: ["trace"],
		})

		const cells = wrapper.get(".divide-y > div").findAll(".truncate")
		const keyCell = cells[0]
		const valueCell = cells[1]

		expect(keyCell?.findAll("mark").length ?? 0).toBe(0)
		expect(valueCell?.findAll("mark").length ?? 0).toBeGreaterThan(0)
	})

	it("keeps original offsets when highlighting keys and values", async ({
		expect,
	}) => {
		const wrapper = await mountTable({
			entries: [
				{
					key: "İabc",
					value: "İabc",
					filter: { key: "İabc", value: "İabc", indexed: false },
				},
			],
			terms: ["abc"],
			highlightKeys: true,
		})

		const cells = wrapper.get(".divide-y > div").findAll(".truncate")

		expect(cells[0]?.find("mark").text()).toBe("abc")
		expect(cells[1]?.find("mark").text()).toBe("abc")
	})
})

function mountTable(props: {
	entries: FieldRow[]
	terms?: readonly string[]
	highlightKeys?: boolean
}) {
	return mountUnderTooltipProvider(FieldTable, { props })
}

// the table inside the tooltip provider, which holds its emitted events
function table(wrapper: VueWrapper) {
	return wrapper.findComponent(FieldTable)
}

// each row's key and value, which are the cells that truncate
function rows(wrapper: VueWrapper): string[][] {
	return wrapper
		.findAll(".divide-y > div")
		.map((row) => row.findAll(".truncate").map((cell) => cell.text()))
}
