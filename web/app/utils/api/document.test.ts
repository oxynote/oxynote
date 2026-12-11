import { describe, it, vi } from "vitest"
import {
	DocumentHookType,
	docNameByIdInDocumentTree,
	defaultDocumentHookState,
	documentRoleAllows,
	firstOpenableDocument,
	isDocumentRestricted,
	isIdInDocumentTree,
	makeWsDocumentMaintainersChangeTopic,
	makeWsDocumentMetadataChangeTopic,
	makeWsDocumentReviewersChangeTopic,
	makeWsHooksChangeTopic,
	type DocumentTreeElement,
} from "./document"

function element(
	id: string,
	children?: DocumentTreeElement[] | null,
): DocumentTreeElement {
	return {
		id,
		documentName: `doc-${id}`,
		icon: "icon",
		protected: false,
		children,
	}
}

const tree = [element("a", [element("b", [element("c")]), element("d", null)])]

describe("makeWsDocumentMetadataChangeTopic", () => {
	it("builds the metadata change topic for the document", ({ expect }) => {
		expect(makeWsDocumentMetadataChangeTopic("d1")).toBe(
			"change@documents.d1.metadata",
		)
	})
})

describe("makeWsDocumentMaintainersChangeTopic", () => {
	it("builds the maintainers change topic for the document", ({ expect }) => {
		expect(makeWsDocumentMaintainersChangeTopic("d1")).toBe(
			"change@documents.d1.maintainers",
		)
	})
})

describe("makeWsDocumentReviewersChangeTopic", () => {
	it("builds the reviewers change topic for the document", ({ expect }) => {
		expect(makeWsDocumentReviewersChangeTopic("d1")).toBe(
			"change@documents.d1.reviewers",
		)
	})
})

describe("makeWsHooksChangeTopic", () => {
	it("builds the hooks change topic for the document", ({ expect }) => {
		expect(makeWsHooksChangeTopic("d1")).toBe("change@documents.d1.hooks")
	})
})

describe("documentRoleAllows", () => {
	it.for([
		{ role: "admin", least: "editor", expected: true },
		{ role: "editor", least: "editor", expected: true },
		{ role: "viewer", least: "editor", expected: false },
		{ role: "hidden", least: "viewer", expected: false },
		{ role: undefined, least: "viewer", expected: false },
	] as const)(
		"answers $expected for $role against $least",
		({ role, least, expected }, { expect }) => {
			expect(documentRoleAllows(role, least)).toBe(expected)
		},
	)
})

describe("isDocumentRestricted", () => {
	it.for([
		{ role: "hidden", expected: true },
		{ role: "viewer", expected: false },
		{ role: undefined, expected: false },
	] as const)(
		"answers $expected for a $role row",
		({ role, expected }, { expect }) => {
			expect(isDocumentRestricted({ ...element("a"), role: role })).toBe(
				expected,
			)
		},
	)
})

describe("firstOpenableDocument", () => {
	it("returns the first top-level page the user can open", ({ expect }) => {
		const open = element("b")

		expect(
			firstOpenableDocument([{ ...element("a"), role: "hidden" }, open]),
		).toBe(open)
	})

	it("looks one level down at a time below hidden pages", ({ expect }) => {
		const shallow = element("c")
		const restricted = (id: string, children: DocumentTreeElement[]) => ({
			...element(id, children),
			role: "hidden" as const,
		})

		expect(
			firstOpenableDocument([
				restricted("a", [restricted("a1", [element("deep")])]),
				restricted("b", [shallow]),
			]),
		).toBe(shallow)
	})

	it("passes over the skipped page and everything below it", ({ expect }) => {
		const next = element("b")

		expect(
			firstOpenableDocument([element("a", [element("a1")]), next], "a"),
		).toBe(next)
	})

	it("returns null when no page can be opened", ({ expect }) => {
		expect(
			firstOpenableDocument([{ ...element("a"), role: "hidden" }]),
		).toBeNull()
	})
})

describe("isIdInDocumentTree", () => {
	it.for([
		{ name: "finds a top-level element", id: "a", expected: true },
		{ name: "finds a deeply nested element", id: "c", expected: true },
		{ name: "handles null children", id: "d", expected: true },
		{ name: "rejects an unknown id", id: "x", expected: false },
	])("$name", ({ id, expected }, { expect }) => {
		expect(isIdInDocumentTree(tree, id)).toBe(expected)
	})

	it("returns false for an empty tree", ({ expect }) => {
		expect(isIdInDocumentTree([], "a")).toBe(false)
	})
})

describe("docNameByIdInDocumentTree", () => {
	it.for([
		{
			name: "returns the name of a top-level element",
			id: "a",
			expected: "doc-a",
		},
		{
			name: "returns the name of a nested element",
			id: "c",
			expected: "doc-c",
		},
		{ name: "returns null for an unknown id", id: "x", expected: null },
	])("$name", ({ id, expected }, { expect }) => {
		expect(docNameByIdInDocumentTree(tree, id)).toBe(expected)
	})
})

describe("defaultDocumentHookState", () => {
	it("returns an empty state for the scheduled reminder", ({ expect }) => {
		expect(
			defaultDocumentHookState(DocumentHookType.ScheduledReminder),
		).toEqual({})
	})

	it("stamps the url watcher state with the current time", ({ expect }) => {
		vi.useFakeTimers()
		vi.setSystemTime(new Date("2024-06-15T12:00:00Z"))

		try {
			expect(defaultDocumentHookState(DocumentHookType.URLWatcher)).toEqual({
				lastCheckedAt: new Date("2024-06-15T12:00:00Z"),
			})
		} finally {
			vi.useRealTimers()
		}
	})

	it("returns an empty checksum state for github tracking", ({ expect }) => {
		expect(defaultDocumentHookState(DocumentHookType.GitHubTracking)).toEqual({
			pathsChecksums: {},
		})
	})

	it("returns an empty digest state for the container image watcher", ({
		expect,
	}) => {
		expect(
			defaultDocumentHookState(DocumentHookType.ContainerImageWatcher),
		).toEqual({
			digest: "",
		})
	})
})

describe("documentBranchLabel", () => {
	it.for([
		{
			name: "calls the default branch the main one, whatever its name",
			input: { name: "trunk", default: true },
			expected: [
				"general.branch-labels.main",
				"general.branch-labels.main-short",
			],
		},
		{
			name: "calls the review workflow's branch the draft",
			input: { name: DOCUMENT_DRAFT_BRANCH_NAME, default: false },
			expected: [
				"general.branch-labels.draft",
				"general.branch-labels.draft-short",
			],
		},
		{
			name: "shows any other branch by its own name",
			input: { name: "feature-x", default: false },
			expected: ["feature-x", "feature-x"],
		},
	])("$name, in its long and short form", ({ input, expected }, { expect }) => {
		expect([
			documentBranchLabel(input, (key) => key),
			documentBranchLabel(input, (key) => key, true),
		]).toEqual(expected)
	})
})
