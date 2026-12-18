package strutil

import (
	"errors"
	"strings"
	"testing"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
)

func Test_Ellipsize(t *testing.T) {
	cc := map[string]struct {
		Input  string
		MaxLen int
		Result string
	}{
		"Shorter than limit":     {Input: "abc", MaxLen: 5, Result: "abc"},
		"Exactly at limit":       {Input: "abcde", MaxLen: 5, Result: "abcde"},
		"Longer than limit":      {Input: "abcdef", MaxLen: 5, Result: "abcde…"},
		"Zero limit passthrough": {Input: "abcdef", MaxLen: 0, Result: "abcdef"},
		"Negative limit":         {Input: "abcdef", MaxLen: -1, Result: "abcdef"},
		"Multibyte runes":        {Input: "ąčęėįš", MaxLen: 3, Result: "ąčę…"},
		"Empty input":            {Input: "", MaxLen: 3, Result: ""},
		"Multibyte at limit":     {Input: "ąčę", MaxLen: 3, Result: "ąčę"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, Ellipsize(c.Input, c.MaxLen))
		})
	}
}

func Test_Preview(t *testing.T) {
	cc := map[string]struct {
		Input  string
		MaxLen int
		Result string
	}{
		"Newlines collapse":  {Input: "a\nb\nc", MaxLen: 10, Result: "a b c"},
		"Whitespace trimmed": {Input: "  x  ", MaxLen: 10, Result: "x"},
		"Long text elided":   {Input: "abcdef", MaxLen: 3, Result: "abc…"},
		"Empty input":        {Input: "", MaxLen: 3, Result: ""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, Preview(c.Input, c.MaxLen))
		})
	}
}

func Test_ValidateName(t *testing.T) {
	t.Parallel()

	errEmpty := errors.New("empty")
	errLong := errors.New("long")

	cc := map[string]struct {
		Name string
		Err  error
	}{
		"Empty name":                 {Err: errEmpty},
		"Name at the length limit":   {Name: strings.Repeat("é", 5)},
		"Name over the length limit": {Name: strings.Repeat("é", 6), Err: errLong},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, ValidateName(c.Name, 5, errEmpty, errLong))
		})
	}
}

func Test_CompareNatural(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		A      string
		B      string
		Result int
	}{
		"Equal":                 {A: "a1", B: "a1", Result: 0},
		"Smaller number first":  {A: "2-setup", B: "10-deploy", Result: -1},
		"Leading zeros":         {A: "007", B: "7", Result: 0},
		"Case is ignored":       {A: "Apple", B: "banana", Result: -1},
		"Prefix first":          {A: "page", B: "page 2", Result: -1},
		"Text after the number": {A: "1b", B: "1a", Result: 1},
		"Number before text":    {A: "1", B: "a", Result: -1},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, CompareNatural(c.A, c.B))
		})
	}
}

func Test_leadingDigits(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		S      string
		Result string
	}{
		"Digits then text": {S: "12ab", Result: "12"},
		"Only digits":      {S: "12", Result: "12"},
		"No digits":        {S: "ab", Result: ""},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, leadingDigits(c.S))
		})
	}
}

func Test_DecodeUTF16(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		B      []byte
		Result string
		OK     bool
	}{
		"No byte order mark": {B: []byte("hi"), Result: "", OK: false},
		"Little endian":      {B: []byte{0xFF, 0xFE, 'h', 0, 0xE9, 0}, Result: "hé", OK: true},
		"Big endian":         {B: []byte{0xFE, 0xFF, 0, 'h', 0, 'i'}, Result: "hi", OK: true},
		"Surrogate pair":     {B: []byte{0xFF, 0xFE, 0x3D, 0xD8, 0x00, 0xDE}, Result: "😀", OK: true},
		"Odd last byte":      {B: []byte{0xFF, 0xFE, 'h', 0, 'i'}, Result: "h", OK: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			result, ok := DecodeUTF16(c.B)
			assert.Equal(t, c.Result, result)
			assert.Equal(t, c.OK, ok)
		})
	}
}
