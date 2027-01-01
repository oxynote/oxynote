import { mountSuspended } from "@nuxt/test-utils/runtime"
import { enableAutoUnmount, flushPromises } from "@vue/test-utils"
import { afterEach, beforeEach, describe, it } from "vitest"
import InlineSelect from "./InlineSelect.vue"
import { clearTeleportedOverlays } from "../test-helpers"

const OPTIONS = [
	{ value: "read", label: "Read", description: "View everything" },
	{ value: "write", label: "Write", disabled: true },
	{ value: "off", label: "Off" },
]

// the option list is teleported into the shared <body>
describe("<InlineSelect>", { concurrent: false }, () => {
	enableAutoUnmount(afterEach)
	beforeEach(clearTeleportedOverlays)

	it("shows the label, even when no option has the value", async ({
		expect,
	}) => {
		const wrapper = await mountSelect({ modelValue: "custom", label: "Custom" })

		expect(wrapper.get("[role='combobox']").text()).toBe("Custom")
	})

	it("lists every option with its description", async ({ expect }) => {
		const options = await openOptions(await mountSelect())

		expect(
			options.map((option) =>
				Array.from(option.querySelectorAll(".flex-col > span"), (text) =>
					text.textContent.trim(),
				),
			),
		).toEqual([["Read", "View everything"], ["Write"], ["Off"]])
	})

	it("blocks only the disabled options", async ({ expect }) => {
		const options = await openOptions(await mountSelect())

		expect(
			options.map((option) => option.hasAttribute("data-disabled")),
		).toEqual([false, true, false])
	})

	it("emits the picked value", async ({ expect }) => {
		const wrapper = await mountSelect()
		const options = await openOptions(wrapper)
		options[2]?.dispatchEvent(
			new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
		)
		await flushPromises()

		expect(wrapper.emitted("update:modelValue")).toEqual([["off"]])
	})

	it("is named by the given text and its own label", async ({ expect }) => {
		const wrapper = await mountSelect({ labelledby: "tags" })
		const button = wrapper.get("[role='combobox']")

		expect(button.attributes("aria-labelledby")?.split(" ")).toEqual([
			"tags",
			button.attributes("id"),
		])
	})

	it("is named by its label alone without one", async ({ expect }) => {
		const wrapper = await mountSelect()

		expect(
			wrapper.get("[role='combobox']").attributes("aria-labelledby"),
		).toBeUndefined()
	})
})

function mountSelect(
	props: { modelValue?: string; label?: string; labelledby?: string } = {},
) {
	return mountSuspended(InlineSelect, {
		props: { modelValue: "read", label: "Read", options: OPTIONS, ...props },
	})
}

async function openOptions(wrapper: Awaited<ReturnType<typeof mountSelect>>) {
	await wrapper.get("[role='combobox']").trigger("keydown", { key: "Enter" })
	await nextTick()

	return Array.from(
		document.body.querySelectorAll<HTMLElement>("[role='option']"),
	)
}
