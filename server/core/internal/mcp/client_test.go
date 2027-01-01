package mcp

import (
	"strings"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.IgnoreBleveWorkers())
}

func Test_Client_ApplyUpdate(t *testing.T) {
	t.Parallel()

	stored := Client{
		ID:             "client1",
		ConsentID:      "consent1",
		Name:           null.StringFrom("Laptop"),
		RegisteredName: null.StringFrom("Claude Code"),
		Permissions:    _readPermissions,
	}

	writeDocuments := _readPermissions
	writeDocuments.Documents = AccessWrite

	cc := map[string]struct {
		Input  UpdateInput
		Result Client
		Err    error
	}{
		"Invalid input": {
			Input: UpdateInput{Name: null.StringFrom(" "), Permissions: _readPermissions},
			Err:   ErrInvalidName,
		},
		"Name is kept when not set": {
			Input: UpdateInput{Permissions: writeDocuments},
			Result: Client{
				ID:             "client1",
				ConsentID:      "consent1",
				Name:           null.StringFrom("Laptop"),
				RegisteredName: null.StringFrom("Claude Code"),
				Permissions:    writeDocuments,
			},
		},
		"Successful update": {
			Input: UpdateInput{Name: null.StringFrom(" Work "), Permissions: writeDocuments},
			Result: Client{
				ID:             "client1",
				ConsentID:      "consent1",
				Name:           null.StringFrom("Work"),
				RegisteredName: null.StringFrom("Claude Code"),
				Permissions:    writeDocuments,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := stored.ApplyUpdate(c.Input)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_UpdateInput_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Input UpdateInput
		Err   error
	}{
		"Blank name": {
			Input: UpdateInput{Name: null.StringFrom("  "), Permissions: _readPermissions},
			Err:   ErrInvalidName,
		},
		"Name too long": {
			Input: UpdateInput{Name: null.StringFrom(strings.Repeat("ž", 129)), Permissions: _readPermissions},
			Err:   ErrNameTooLong,
		},
		"Invalid permissions": {
			Input: UpdateInput{Name: null.StringFrom("Laptop")},
			Err:   ErrInvalidAccess,
		},
		"Successful validation without a name": {
			Input: UpdateInput{Permissions: _readPermissions},
		},
		"Successful validation of the longest name": {
			Input: UpdateInput{
				Name:        null.StringFrom(" " + strings.Repeat("ž", 128) + " "),
				Permissions: _readPermissions,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Input.Validate())
		})
	}
}

func Test_UpdateInput_sanitize(t *testing.T) {
	t.Parallel()

	assert.Equal(t, UpdateInput{}, UpdateInput{}.sanitize())
	assert.Equal(
		t,
		UpdateInput{Name: null.StringFrom("Work laptop"), Permissions: _readPermissions},
		UpdateInput{Name: null.StringFrom(" Work laptop\n"), Permissions: _readPermissions}.sanitize(),
	)
}
