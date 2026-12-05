import { mountSuspended } from "@nuxt/test-utils/runtime"
import { describe, it } from "vitest"
import SectionLabel from "./SectionLabel.vue"

const LABEL = "Section under test"
const ACTION = "Section action"

describe("<SectionLabel>", () => {
	it("renders the label as a heading", async ({ expect }) => {
		const wrapper = await mountLabel()

		expect(wrapper.get("h3").text()).toBe(LABEL)
	})

	it("renders the action after the heading", async ({ expect }) => {
		const wrapper = await mountLabel()

		expect(wrapper.get("h3 + button").text()).toBe(ACTION)
	})

	it("renders the heading alone when no action is given", async ({
		expect,
	}) => {
		const wrapper = await mountLabel({ action: false })

		expect.soft(wrapper.get("h3").text()).toBe(LABEL)
		expect.soft(wrapper.findAll("h3 ~ *")).toHaveLength(0)
	})
})

function mountLabel(options: { action: boolean } = { action: true }) {
	return mountSuspended(SectionLabel, {
		slots: {
			default: () => LABEL,
			...(options.action
				? { action: () => h("button", { type: "button" }, ACTION) }
				: {}),
		},
	})
}
