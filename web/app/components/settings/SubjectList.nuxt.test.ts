import { mountSuspended } from "@nuxt/test-utils/runtime"
import { describe, it } from "vitest"
import type { ListedSubject } from "~/components/access/subject"
import SubjectList from "./SubjectList.vue"
import { findButtonByText } from "../test-helpers"

const TEAM: ListedSubject = {
	type: "group",
	id: "g1",
	name: "Platform",
	description: "Team, 4 people",
}
const PERSON: ListedSubject = {
	type: "user",
	id: "u1",
	name: "ada",
	description: "ada@oxynote.test",
}

describe("<SubjectList>", () => {
	it("lists each subject with its name and description", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectList, {
			props: { subjects: [TEAM, PERSON], emptyText: "Nobody yet" },
		})

		expect(wrapper.text()).toContain("Platform")
		expect(wrapper.text()).toContain("Team, 4 people")
		expect(wrapper.text()).toContain("ada")
		expect(wrapper.text()).toContain("ada@oxynote.test")
		expect(wrapper.text()).not.toContain("Nobody yet")
		// a hairline separates the two rows
		expect(wrapper.findAll(".h-px")).toHaveLength(1)
	})

	it("shows the empty text when there are no subjects", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectList, {
			props: { subjects: [], emptyText: "Nobody yet" },
		})

		expect(wrapper.text()).toBe("Nobody yet")
	})

	it("offers no remove buttons without a hint", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectList, {
			props: { subjects: [TEAM, PERSON], emptyText: "Nobody yet" },
		})

		expect(wrapper.findAll("button")).toHaveLength(0)
	})

	it("names each row's remove button with the hint", async ({ expect }) => {
		const wrapper = await mountSuspended(SubjectList, {
			props: {
				subjects: [TEAM, PERSON],
				emptyText: "Nobody yet",
				removeHint: (name: string) => `Remove ${name}`,
			},
		})

		expect(wrapper.findAll("button").map((b) => b.text())).toEqual([
			"Remove Platform",
			"Remove ada",
		])
	})

	it("asks to remove the subject whose button is pressed", async ({
		expect,
	}) => {
		const wrapper = await mountSuspended(SubjectList, {
			props: {
				subjects: [TEAM, PERSON],
				emptyText: "Nobody yet",
				removeHint: (name: string) => `Remove ${name}`,
			},
		})
		await findButtonByText(wrapper, "Remove ada").trigger("click")

		expect(wrapper.emitted("remove")).toEqual([[PERSON]])
	})
})
