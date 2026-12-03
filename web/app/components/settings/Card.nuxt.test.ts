import { mountSuspended } from "@nuxt/test-utils/runtime"
import { describe, it } from "vitest"
import Card from "./Card.vue"

describe("<Card>", () => {
	it("renders its content in the order given", async ({ expect }) => {
		const wrapper = await mountSuspended(Card, {
			slots: { default: () => [h("p", "First row"), h("p", "Second row")] },
		})

		expect(wrapper.findAll("p").map((row) => row.text())).toEqual([
			"First row",
			"Second row",
		])
	})
})
