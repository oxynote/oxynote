import { mountSuspended } from "@nuxt/test-utils/runtime"
import { flushPromises, type VueWrapper } from "@vue/test-utils"
import { afterEach, describe, it, vi } from "vitest"
import CopyButton from "./CopyButton.vue"

const TEXT = "http://oxynote.test/api/mcp"
const LABEL = "Copy the address"
const COPIED_LABEL = "Address copied"

// the clipboard is a browser-wide object and the copied state runs on the
// clock, so these tests cannot interleave
describe("<CopyButton>", { concurrent: false }, () => {
	afterEach(() => {
		vi.useRealTimers()
	})

	it("shows the copy icon and label before it is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountButton()

		expect.soft(wrapper.text()).toBe(LABEL)
		expect.soft(iconName(wrapper)).toBe("mingcute:copy-2-line")
	})

	it("copies its text and shows that it copied", async ({ expect }) => {
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockResolvedValue(undefined)
		const wrapper = await mountButton()

		await wrapper.trigger("click")
		await flushPromises()

		expect.soft(writeText).toHaveBeenCalledTimes(1)
		expect.soft(writeText).toHaveBeenCalledWith(TEXT)
		expect.soft(wrapper.text()).toBe(COPIED_LABEL)
		expect.soft(iconName(wrapper)).toBe("mingcute:check-line")
	})

	it("goes back to the copy icon and label 700ms after copying", async ({
		expect,
	}) => {
		vi.spyOn(navigator.clipboard, "writeText").mockResolvedValue(undefined)
		const wrapper = await mountButton()
		vi.useFakeTimers()
		await wrapper.trigger("click")
		await flushPromises()
		await vi.advanceTimersByTimeAsync(699)
		expect(wrapper.text()).toBe(COPIED_LABEL)

		await vi.advanceTimersByTimeAsync(1)

		expect.soft(wrapper.text()).toBe(LABEL)
		expect.soft(iconName(wrapper)).toBe("mingcute:copy-2-line")
	})

	it("keeps the copy icon and label when the clipboard refuses", async ({
		expect,
	}) => {
		const writeText = vi
			.spyOn(navigator.clipboard, "writeText")
			.mockRejectedValue(new Error("denied"))
		const errorHandler = vi.fn()
		const wrapper = await mountButton({}, errorHandler)

		await wrapper.trigger("click")
		await flushPromises()

		expect.soft(writeText).toHaveBeenCalledTimes(1)
		expect.soft(wrapper.text()).toBe(LABEL)
		expect.soft(iconName(wrapper)).toBe("mingcute:copy-2-line")
		expect.soft(errorHandler).toHaveBeenCalledTimes(0)
	})

	it("sizes its icon with the given class", async ({ expect }) => {
		const wrapper = await mountButton({ iconClass: "size-3" })

		expect(wrapper.get(".iconify").classes()).toContain("size-3")
	})
})

function mountButton(
	props: { iconClass?: string } = {},
	errorHandler?: (error: unknown) => void,
) {
	return mountSuspended(CopyButton, {
		props: { text: TEXT, label: LABEL, copiedLabel: COPIED_LABEL, ...props },
		global: errorHandler ? { config: { errorHandler } } : {},
	})
}

// @nuxt/icon renders the icon's name as an i-<name> class
function iconName(wrapper: VueWrapper): string | undefined {
	return wrapper
		.get(".iconify")
		.classes()
		.find((c) => c.startsWith("i-"))
		?.slice("i-".length)
}
