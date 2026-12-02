const RELEASE_VERSION_PATTERN = /^\d+\.\d+\.\d+$/

// a release is a plain x.y.z
export function isReleaseVersion(version: string): boolean {
	return RELEASE_VERSION_PATTERN.test(version)
}
