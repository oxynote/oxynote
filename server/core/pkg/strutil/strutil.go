package strutil

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Ellipsize returns at most maxLen runes of s, appending a single
// ellipsis rune when the input was longer. A non-positive maxLen
// returns s unchanged.
func Ellipsize(s string, maxLen int) string {
	if maxLen <= 0 {
		return s
	}

	if len(s) <= maxLen {
		return s
	}

	// walk only up to the cut, since s may be large.
	n := 0

	for i := range s {
		if n == maxLen {
			return s[:i] + "…"
		}

		n++
	}

	return s
}

// Preview returns at most maxLen runes of s, collapsed to a single line
// and trimmed, elided the way Ellipsize does.
func Preview(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)

	return Ellipsize(s, maxLen)
}

// ValidateName reports whether a trimmed name is usable: it fails with
// emptyErr when the name is empty, and with longErr when it holds more
// than maxLen runes.
func ValidateName(name string, maxLen int, emptyErr, longErr error) error {
	if name == "" {
		return emptyErr
	}

	if utf8.RuneCountInString(name) > maxLen {
		return longErr
	}

	return nil
}

// CompareNatural orders a and b the way people read numbers in names, so
// "2-setup" comes before "10-deploy". Letters compare without case.
func CompareNatural(a, b string) int {
	for a != "" && b != "" {
		da, db := leadingDigits(a), leadingDigits(b)
		if da != "" && db != "" {
			na, nb := strings.TrimLeft(da, "0"), strings.TrimLeft(db, "0")
			if c := cmp.Or(cmp.Compare(len(na), len(nb)), strings.Compare(na, nb)); c != 0 {
				return c
			}

			a, b = a[len(da):], b[len(db):]

			continue
		}

		ra, sa := utf8.DecodeRuneInString(a)
		rb, sb := utf8.DecodeRuneInString(b)

		if c := cmp.Compare(unicode.ToLower(ra), unicode.ToLower(rb)); c != 0 {
			return c
		}

		a, b = a[sa:], b[sb:]
	}

	return cmp.Compare(len(a), len(b))
}

// leadingDigits returns the ASCII digits s starts with.
func leadingDigits(s string) string {
	end := strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	if end < 0 {
		return s
	}

	return s[:end]
}

// DecodeUTF16 returns b decoded from UTF-16 when it starts with a UTF-16
// byte order mark, and reports whether it does. The mark is left out.
func DecodeUTF16(b []byte) (string, bool) {
	var order binary.ByteOrder

	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		order = binary.LittleEndian
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		order = binary.BigEndian
	default:
		return "", false
	}

	var units []uint16
	for i := 2; i+1 < len(b); i += 2 {
		units = append(units, order.Uint16(b[i:]))
	}

	return string(utf16.Decode(units)), true
}
