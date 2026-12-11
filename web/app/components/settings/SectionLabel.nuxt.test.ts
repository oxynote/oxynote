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

	it.for([
		{ count: 3, expected: "3" },
		{ count: 0, expected: "0" },
	])(
		"shows a count of $count in a pill after the label",
		async ({ count, expected }, { expect }) => {
			const wrapper = await mountLabel({ action: false, count: count })

			expect.soft(wrapper.get("h3 > span").text()).toBe(expected)
			expect.soft(ownText(wrapper.get("h3").element)).toBe(LABEL)
		},
	)

	it("shows no pill when no count is given", async ({ expect }) => {
		const wrapper = await mountLabel({ action: false })

		expect(wrapper.find("h3 > span").exists()).toBe(false)
	})
})

function mountLabel(
	options: { action: boolean; count?: number } = { action: true },
) {
	return mountSuspended(SectionLabel, {
		props: { count: options.count },
		slots: {
			default: () => LABEL,
			...(options.action
				? { action: () => h("button", { type: "button" }, ACTION) }
				: {}),
		},
	})
}

// the heading's own text, outside the pill
function ownText(element: Element) {
	return Array.from(element.childNodes)
		.filter((node) => node.nodeType === Node.TEXT_NODE)
		.map((node) => node.textContent)
		.join("")
		.trim()
}
