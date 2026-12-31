import { describe, it } from "vitest"
import {
	DataSourceType,
	isDataSourceElasticsearchBased,
	dataSourceSupportsLucene,
	isDataSourceSQLBased,
} from "./index"

describe("isDataSourceSQLBased", () => {
	it.for([
		{ type: DataSourceType.PostgreSQL, expected: true },
		{ type: DataSourceType.Supabase, expected: true },
		{ type: DataSourceType.MySQL, expected: true },
		{ type: DataSourceType.MariaDB, expected: true },
		{ type: DataSourceType.Prometheus, expected: false },
		{ type: DataSourceType.VictoriaMetrics, expected: false },
		{ type: DataSourceType.Loki, expected: false },
		{ type: DataSourceType.VictoriaLogs, expected: false },
		{ type: DataSourceType.OpenSearch, expected: false },
		{ type: DataSourceType.Elasticsearch, expected: false },
		{ type: null, expected: false },
		{ type: undefined, expected: false },
	])("returns $expected for $type", ({ type, expected }, { expect }) => {
		expect(isDataSourceSQLBased(type)).toBe(expected)
	})
})

describe("isDataSourceElasticsearchBased", () => {
	it.for([
		{ type: DataSourceType.OpenSearch, expected: true },
		{ type: DataSourceType.Elasticsearch, expected: true },
		{ type: DataSourceType.Prometheus, expected: false },
		{ type: DataSourceType.VictoriaMetrics, expected: false },
		{ type: DataSourceType.Loki, expected: false },
		{ type: DataSourceType.VictoriaLogs, expected: false },
		{ type: DataSourceType.PostgreSQL, expected: false },
		{ type: DataSourceType.Supabase, expected: false },
		{ type: DataSourceType.MySQL, expected: false },
		{ type: DataSourceType.MariaDB, expected: false },
		{ type: null, expected: false },
		{ type: undefined, expected: false },
	])("returns $expected for $type", ({ type, expected }, { expect }) => {
		expect(isDataSourceElasticsearchBased(type)).toBe(expected)
	})
})

describe("dataSourceSupportsLucene", () => {
	it.for([
		{ type: DataSourceType.OpenSearch, expected: true },
		{ type: DataSourceType.Elasticsearch, expected: true },
		{ type: DataSourceType.Prometheus, expected: false },
		{ type: DataSourceType.VictoriaMetrics, expected: false },
		{ type: DataSourceType.Loki, expected: false },
		{ type: DataSourceType.VictoriaLogs, expected: false },
		{ type: DataSourceType.PostgreSQL, expected: false },
		{ type: DataSourceType.Supabase, expected: false },
		{ type: DataSourceType.MySQL, expected: false },
		{ type: DataSourceType.MariaDB, expected: false },
		{ type: null, expected: false },
		{ type: undefined, expected: false },
	])("returns $expected for $type", ({ type, expected }, { expect }) => {
		expect(dataSourceSupportsLucene(type)).toBe(expected)
	})
})
