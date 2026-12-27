import { readFileSync, writeFileSync } from "node:fs"
import { join } from "node:path"

const wrapperLibrary = "/usr/lib/libnss_wrapper.so"

// userNameEnv returns the variables that give the current uid a name, or
// none when passwdFile already has one. initdb and single-user postgres
// refuse to run without a name, and `docker run --user` can pick any uid.
// The wrapper reads the name from files written to dir.
export function userNameEnv(
	passwdFile: string,
	dir: string,
	uid: number,
	gid: number,
): Record<string, string> {
	const named = readFileSync(passwdFile, "utf8")
		.split("\n")
		.some((line) => line.split(":")[2] === String(uid))

	if (named) {
		return {}
	}

	const passwd = join(dir, "oxynote-passwd")
	const group = join(dir, "oxynote-group")

	writeFileSync(
		passwd,
		`oxynote:x:${uid}:${gid}::/oxynote:/sbin/nologin\n`,
	)
	writeFileSync(group, `oxynote:x:${gid}:\n`)

	return {
		LD_PRELOAD: wrapperLibrary,
		NSS_WRAPPER_PASSWD: passwd,
		NSS_WRAPPER_GROUP: group,
	}
}
