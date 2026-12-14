// whether a request failed because another team has the name
export function isTeamNameTaken(error: unknown): boolean {
	const { statusCode, data } = (error ?? {}) as {
		statusCode?: unknown
		data?: { code?: unknown } | null
	}

	return statusCode === 409 && data?.code === ACCESS_GROUP_DUPLICATE_NAME_CODE
}
