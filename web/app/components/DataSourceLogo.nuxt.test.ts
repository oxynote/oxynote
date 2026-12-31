import { mountSuspended } from "@nuxt/test-utils/runtime"
import { describe, it } from "vitest"
import DataSourceLogo from "./DataSourceLogo.vue"
import { renderedIconNames } from "./test-helpers"

describe("<DataSourceLogo>", () => {
	it.for([
		{ type: DataSourceType.Prometheus, expected: "devicon:prometheus" },
		{
			type: DataSourceType.VictoriaMetrics,
			expected: "simple-icons:victoriametrics",
		},
		{ type: DataSourceType.Loki, expected: "custom-icons:loki" },
		{
			type: DataSourceType.VictoriaLogs,
			expected: "simple-icons:victoriametrics",
		},
		{ type: DataSourceType.OpenSearch, expected: "custom-icons:opensearch" },
		{
			type: DataSourceType.Elasticsearch,
			expected: "custom-icons:elasticsearch",
		},
		{ type: DataSourceType.PostgreSQL, expected: "devicon:postgresql" },
		{ type: DataSourceType.Supabase, expected: "devicon:supabase" },
		{ type: DataSourceType.MySQL, expected: "devicon:mysql" },
		{ type: DataSourceType.MariaDB, expected: "devicon:mariadb" },
	])("shows the $type logo", async ({ type, expected }, { expect }) => {
		const wrapper = await mountSuspended(DataSourceLogo, {
			props: { type: type },
		})

		expect(renderedIconNames(wrapper)).toEqual([expected])
	})

	it.for([
		{
			type: DataSourceType.VictoriaMetrics,
			expected: "text-data-source-victoriametrics",
		},
		{
			type: DataSourceType.VictoriaLogs,
			expected: "text-data-source-victorialogs",
		},
	])(
		"colours the $type logo with its theme token",
		async ({ type, expected }, { expect }) => {
			const wrapper = await mountSuspended(DataSourceLogo, {
				props: { type: type },
			})

			expect(wrapper.get(".iconify").classes()).toContain(expected)
		},
	)

	it("leaves a full-colour logo uncoloured", async ({ expect }) => {
		const wrapper = await mountSuspended(DataSourceLogo, {
			props: { type: DataSourceType.Prometheus },
		})

		expect(
			wrapper
				.get(".iconify")
				.classes()
				.some((c) => c.startsWith("text-data-source-")),
		).toBe(false)
	})

	it("falls back to the prometheus logo for a type this build does not know", async ({
		expect,
	}) => {
		const wrapper = await mountSuspended(DataSourceLogo, {
			props: { type: "clickhouse" as unknown as DataSourceType },
		})

		expect(renderedIconNames(wrapper)).toEqual(["devicon:prometheus"])
	})

	it("keeps the logo inside the circle", async ({ expect }) => {
		const wrapper = await mountSuspended(DataSourceLogo, {
			props: { type: DataSourceType.MySQL },
		})

		expect.soft(wrapper.classes()).toContain("rounded-full")
		expect.soft(wrapper.get(".iconify").classes()).toContain("size-2/3")
	})
})
