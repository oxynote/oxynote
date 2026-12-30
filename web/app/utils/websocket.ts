interface APIEvent {
	topic: string
	payload: object
	success: boolean
	id: number
}

export function extractFromTopic(
	topic: string,
): [string, string, string[], string] {
	let strs = topic.split("~")
	if (strs.length != 2) {
		return ["", "", [], ""]
	}

	// the length checks guarantee every entry read below exists; the
	// destructuring defaults are only here to satisfy noUncheckedIndexedAccess
	const [descriptor = "", cleanTopic = ""] = strs

	strs = cleanTopic.split("@")
	if (strs.length != 2) {
		return ["", "", [], ""]
	}

	const [operation = ""] = strs

	return [descriptor, operation, strs.slice(1), cleanTopic]
}

// what a subscriber is told: an event, or that the connection was lost for
// a while, so events may have been missed
export type TopicMessage =
	{ type: "event"; payload: object } | { type: "missed" }

type TopicHandler = (message: TopicMessage) => void

interface TopicState {
	confirmed: boolean
	missedEvents: boolean
	subIndex: number
	subs: Map<number, TopicHandler>
}

export default class WsState {
	private wsVal: WebSocket | null = null
	private connectionLost = false
	private readonly topics = new Map<string, TopicState>()
	private readonly pendingSubs = new Map<number, string>() // msgIndex:topic
	private msgIndex = 0
	private autoSubTimeout: number

	constructor(autoSubTimeout = 10000) {
		this.autoSubTimeout = autoSubTimeout
		this.runAutoSub()
	}

	set ws(ws: WebSocket | null) {
		this.wsVal = ws
		this.connectionLost = !ws

		if (!ws) {
			this.topics.forEach((state: TopicState) => {
				state.confirmed = false
				state.missedEvents = true
			})
		}
	}

	processMessage(msg: MessageEvent<string>) {
		const ev = JSON.parse(msg.data, jsonReviver) as APIEvent

		// confirm a subscription
		if (ev.success) {
			const topic = this.pendingSubs.get(ev.id)
			if (!topic) {
				return
			}

			this.pendingSubs.delete(ev.id)

			const state = this.topics.get(topic)
			if (!state) {
				// the topic might not exist anymore
				// (early unsub)
				return
			}

			state.confirmed = true

			// only now are new events sure to arrive, so a refetch started
			// here misses nothing
			if (state.missedEvents) {
				state.missedEvents = false
				this.notify(state, { type: "missed" })
			}

			return
		}

		const topic = extractFromTopic(ev.topic)
		if (topic[0] !== "pub") {
			// accept only publish-related payloads
			return
		}

		const state = this.topics.get(topic[3])
		if (!state?.confirmed) {
			return
		}

		this.notify(state, { type: "event", payload: ev.payload })
	}

	// subscribe subscribes to the provided topic and returns an
	// unsubscription function.
	subscribe(topic: string, fn: TopicHandler): () => void {
		let state = this.topics.get(topic)
		if (!state) {
			state = {
				confirmed: false,
				missedEvents: this.connectionLost,
				subIndex: 0,
				subs: new Map<number, TopicHandler>(),
			}
		} else {
			state.subIndex++
		}

		state.subs.set(state.subIndex, fn)
		this.topics.set(topic, state)
		this.subscribeUnconfirmed()

		// don't allow multiple unsubscriptions
		let unsubbed = false
		const delIndex = state.subIndex

		return () => {
			const delState = this.topics.get(topic)
			if (!delState || unsubbed) {
				return
			}

			delState.subs.delete(delIndex)

			if (delState.subs.size === 0) {
				this.topics.delete(topic)
				this.send(false, topic)
			}

			unsubbed = true
		}
	}

	resubscribeAll() {
		this.topics.forEach((state: TopicState) => {
			state.confirmed = false
		})
		this.subscribeUnconfirmed()
	}

	private notify(state: TopicState, message: TopicMessage) {
		state.subs.forEach((fn: TopicHandler) => {
			fn(message)
		})
	}

	private subscribeUnconfirmed() {
		this.topics.forEach((state: TopicState, topic: string) => {
			if (state.confirmed) {
				return
			}

			this.send(true, topic)
		})
	}

	private send(sub: boolean, topic: string) {
		if (!this.wsVal) {
			return
		}

		this.msgIndex++
		let descriptor = "unsub"

		if (sub) {
			descriptor = "sub"
			this.pendingSubs.set(this.msgIndex, topic)
		}

		const msg = {
			topic: `${descriptor}~${topic}`,
			id: this.msgIndex,
		}

		this.wsVal.send(jsonStableStringify(msg))
	}

	private runAutoSub() {
		setInterval(() => {
			this.subscribeUnconfirmed()
		}, this.autoSubTimeout)
	}
}
