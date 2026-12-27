import type { DateValue } from "@internationalized/date"

export const ACTIVITY_TYPES = [
	"content",
	"comments",
	"review",
	"branches",
	"hooks",
	"document",
	"tags",
] as const

export type ActivityType = (typeof ACTIVITY_TYPES)[number]

// a detached thread lost the text or block it was attached to
type ActivityThreadStatus = "open" | "resolved" | "detached"

type ActivityOrigin = "editor" | "assistant" | "mcp" | "automatic"

export interface ActivityFilters {
	types: ActivityType[]
	personId: string | null
	from: DateValue | undefined
	to: DateValue | undefined
	threadStatus: ActivityThreadStatus | null
	branchId: string | null
	origin: ActivityOrigin | null
}

export function defaultActivityFilters(): ActivityFilters {
	return {
		types: [],
		personId: null,
		from: undefined,
		to: undefined,
		threadStatus: null,
		branchId: null,
		origin: null,
	}
}

export function hasActivityFilters(filters: ActivityFilters): boolean {
	return (
		filters.types.length > 0 ||
		filters.personId !== null ||
		filters.from !== undefined ||
		filters.to !== undefined ||
		filters.threadStatus !== null ||
		filters.branchId !== null ||
		filters.origin !== null
	)
}
