import type { Config } from "./env.js"

// core's verdict on the assistant, as its capabilities report it.
export interface AssistantCapability {
	status: "active" | "active-but-weak" | "inactive-too-weak" | "inactive"
	model?: string
}

// featureSummary says which optional features run. The assistant's state
// comes from core, because core turns it off for a model it does not support.
export function featureSummary(
	config: Config,
	assistant: AssistantCapability | undefined,
): string {
	const state = (enabled: boolean) => (enabled ? "on" : "off")

	return (
		`database ${config.databaseDsn === undefined ? "embedded" : "external"}, ` +
		`email ${state(config.smtp !== undefined)}, ` +
		`github app ${state(config.githubApp !== undefined)}, ` +
		`slack app ${state(config.slackApp !== undefined)}, ` +
		`ai assistant ${assistantState(assistant)}, ` +
		`change detection ${state(config.changeDetection !== undefined)}`
	)
}

function assistantState(assistant: AssistantCapability | undefined): string {
	switch (assistant?.status) {
		case "active":
		case "active-but-weak":
			return "on"
		case "inactive-too-weak":
			return `off (model ${assistant.model ?? ""} is not supported)`
		case "inactive":
			return "off"
		case undefined:
			return "unknown"
	}
}
