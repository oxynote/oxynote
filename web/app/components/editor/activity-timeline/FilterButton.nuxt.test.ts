import { mountSuspended } from "@nuxt/test-utils/runtime"
import { describe, it } from "vitest"
import FilterButton from "./FilterButton.vue"

describe("<FilterButton>", () => {
	it("shows the filter's name and value", async ({ expect }) => {
		const wrapper = await mountSuspended(FilterButton, {
			props: { label: "Person", value: "Ada", active: false },
		})

		expect(wrapper.text()).toContain("Person")
		expect(wrapper.text()).toContain("Ada")
		expect(wrapper.find(".font-medium.truncate").exists()).toBe(false)
	})

	it("emphasises the value of a set filter", async ({ expect }) => {
		const wrapper = await mountSuspended(FilterButton, {
			props: { label: "Person", value: "Ada", active: true },
		})

		expect(wrapper.get(".font-medium.truncate").text()).toBe("Ada")
	})
})
