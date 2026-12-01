// fnv1a turns a string into a 32-bit number with FNV-1a. It is fast and
// spreads similar strings far apart, but it is not safe for anything
// secret.
export function fnv1a(text: string): number {
	// the offset basis: the fixed start value FNV-1a defines
	let hash = 0x811c9dc5

	for (let i = 0; i < text.length; i++) {
		hash ^= text.charCodeAt(i)
		// the 32-bit FNV prime. Multiplying by it mixes each character
		// into every bit of the hash
		hash = Math.imul(hash, 0x01000193)
	}

	return hash >>> 0
}
