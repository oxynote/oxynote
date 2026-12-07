package document

import (
	"regexp"
	"strings"
)

var (
	// _linkScheme matches the scheme a link starts with.
	_linkScheme = regexp.MustCompile(`^([a-z][a-z0-9+.-]*):`)

	// _unsafeLinkSchemes are the schemes a link may not use: the editor
	// opens a link as it is, so these would run code or open a local file
	// on a click.
	_unsafeLinkSchemes = map[string]bool{"javascript": true, "vbscript": true, "data": true, "file": true}
)

// LinkScheme returns the lowercase scheme href starts with, or "" for a
// path. Browsers ignore white space and control characters in a scheme,
// so they are dropped before reading it.
func LinkScheme(href string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r <= ' ' {
			return -1
		}

		return r
	}, strings.ToLower(href))

	if m := _linkScheme.FindStringSubmatch(cleaned); m != nil {
		return m[1]
	}

	return ""
}

// IsUnsafeLinkScheme reports whether a link with scheme would run code or
// open a local file on a click.
func IsUnsafeLinkScheme(scheme string) bool {
	return _unsafeLinkSchemes[scheme]
}
