import { mountSuspended } from "@nuxt/test-utils/runtime"
import { flushPromises } from "@vue/test-utils"
import { describe, it } from "vitest"
import SubjectAvatar from "./SubjectAvatar.vue"
import { t } from "../test-helpers"

describe("<SubjectAvatar>", () => {
	it("shows a team's generated picture in a square", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectAvatar, {
			props: { subject: { type: "group", id: "g1", name: "Platform" } },
		})
		await flushPromises()

		const images = wrapper.findAll("img")
		expect(images).toHaveLength(1)
		expect.soft(images[0]?.attributes("src")).toBe(defaultAvatar("team", "g1"))
		expect.soft(images[0]?.attributes("alt")).toBe("")
		expect
			.soft(wrapper.get("[data-slot='avatar']").classes())
			.toContain("rounded-lg")
	})

	it("shows a team's picture when it has one", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectAvatar, {
			props: {
				subject: {
					type: "group",
					id: "g1",
					name: "Platform",
					image: "https://oxynote.test/platform.png",
				},
			},
		})

		const image = wrapper.find(`img[alt='${t("settings.teams.picture-alt")}']`)
		expect(image.exists()).toBe(true)
		expect(image.attributes("src")).toBe("https://oxynote.test/platform.png")
	})

	it("shows a person's picture when they have one", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectAvatar, {
			props: {
				subject: {
					type: "user",
					id: "u1",
					name: "ada",
					image: "https://oxynote.test/ada.png",
				},
			},
		})

		const image = wrapper.find(`img[alt='${t("settings.profile.image-alt")}']`)
		expect(image.exists()).toBe(true)
		expect(image.attributes("src")).toBe("https://oxynote.test/ada.png")
		expect(wrapper.get("[data-slot='avatar']").classes()).toContain(
			"rounded-full",
		)
	})

	it("shows a person's default avatar when they have no picture", async ({
		expect,
	}) => {
		const wrapper = await mountSuspended(SubjectAvatar, {
			props: { subject: { type: "user", id: "u1", name: "ada" } },
		})
		await flushPromises()

		const images = wrapper.findAll("img")
		expect(images).toHaveLength(1)
		expect(images[0]?.attributes("alt")).toBe("")
		expect(wrapper.text()).toBe("")
	})

	it("lets a class change the size", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectAvatar, {
			props: {
				subject: { type: "group", id: "g1", name: "Platform" },
				class: "size-8",
			},
		})

		const avatar = wrapper.get("[data-slot='avatar']")
		expect(avatar.classes()).toContain("size-8")
		expect(avatar.classes()).not.toContain("size-7")
	})
})
