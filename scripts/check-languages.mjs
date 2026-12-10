// compare the code languages the web picker offers with core's copy, which
// the Markdown import maps fence languages to. Print what differs and exit
// 1 when they drift apart.
//
// usage: node scripts/check-languages.mjs
import { readFileSync } from "node:fs"

const webPath = "web/app/components/editor/blocks/code-block/languages.ts"
const corePath = "server/core/internal/document/markdown/language.go"

const read = (path) =>
	readFileSync(new URL(`../${path}`, import.meta.url), "utf8")

// the keys of one map literal, found by the line that opens it.
function keys(source, opening) {
	const body = source.slice(source.indexOf(opening))
	const block = body.slice(0, body.search(/\n\s*}/))

	return [...block.matchAll(/^\t+"?([\w-]+)"?:/gm)].map((m) => m[1]).sort()
}

const web = keys(read(webPath), "const languageNames")
const core = keys(read(corePath), "_languages = map")

if (web.join("\n") === core.join("\n")) {
	process.exit(0)
}

console.error(`${webPath} and ${corePath} differ.`)

for (const id of web.filter((id) => !core.includes(id))) {
	console.error(`  only in languages.ts: ${id}`)
}

for (const id of core.filter((id) => !web.includes(id))) {
	console.error(`  only in language.go:  ${id}`)
}

process.exit(1)
