import { mkdtempSync, readdirSync, readFileSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { describe, it } from "vitest"
import { userNameEnv } from "./user-name.js"

// a temporary folder with a passwd file that names only uid 65532.
function setup() {
	const dir = mkdtempSync(join(tmpdir(), "user-name-"))
	const passwdFile = join(dir, "passwd")
	writeFileSync(
		passwdFile,
		"oxynote:x:65532:65532::/home/oxynote:/bin/sh\n",
	)

	return { dir, passwdFile }
}

describe("userNameEnv", () => {
	it("changes nothing for a uid that has a name", ({ expect }) => {
		const { dir, passwdFile } = setup()

		expect(userNameEnv(passwdFile, dir, 65532, 65532)).toEqual({})
		expect(readdirSync(dir)).toEqual(["passwd"])
	})

	it("names a uid that has none", ({ expect }) => {
		const { dir, passwdFile } = setup()
		const passwd = join(dir, "oxynote-passwd")
		const group = join(dir, "oxynote-group")

		expect(userNameEnv(passwdFile, dir, 99, 100)).toEqual({
			LD_PRELOAD: "/usr/lib/libnss_wrapper.so",
			NSS_WRAPPER_PASSWD: passwd,
			NSS_WRAPPER_GROUP: group,
		})
		expect(readFileSync(passwd, "utf8")).toBe(
			"oxynote:x:99:100::/oxynote:/sbin/nologin\n",
		)
		expect(readFileSync(group, "utf8")).toBe("oxynote:x:100:\n")
	})
})
