import type { DateValue } from "@internationalized/date"

export const ACTIVITY_TIMELINE_TYPES = [
	"content",
	"comments",
	"review",
	"branches",
	"hooks",
	"document",
	"tags",
] as const

export type ActivityTimelineType = (typeof ACTIVITY_TIMELINE_TYPES)[number]

// a detached thread lost the text or block it was attached to
type ActivityTimelineThreadStatus = "open" | "resolved" | "detached"

type ActivityTimelineOrigin = "editor" | "assistant" | "mcp" | "automatic"

export interface ActivityTimelineFilters {
	types: ActivityTimelineType[]
	personId: string | null
	from: DateValue | undefined
	to: DateValue | undefined
	threadStatus: ActivityTimelineThreadStatus | null
	branchId: string | null
	origin: ActivityTimelineOrigin | null
}

export function defaultActivityTimelineFilters(): ActivityTimelineFilters {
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

export function hasActivityTimelineFilters(
	filters: ActivityTimelineFilters,
): boolean {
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
