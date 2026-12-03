import { mountSuspended } from "@nuxt/test-utils/runtime"
import { describe, it } from "vitest"
import DataSourceFeedPills from "./DataSourceFeedPills.vue"
import { t } from "../../test-helpers"

describe("<DataSourceFeedPills>", () => {
	it("shows one pill per feed in the order given", async ({ expect }) => {
		const wrapper = await mountSuspended(DataSourceFeedPills, {
			props: { feeds: ["logs", "metrics"] },
		})

		expect(wrapper.findAll("span").map((pill) => pill.text())).toEqual([
			t("settings.data-sources.filters.logs"),
			t("settings.data-sources.filters.metrics"),
		])
	})

	it("shows nothing without feeds", async ({ expect }) => {
		const wrapper = await mountSuspended(DataSourceFeedPills, {
			props: { feeds: [] },
		})

		expect(wrapper.findAll("span")).toEqual([])
	})
})
