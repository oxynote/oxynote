package mcp

import (
	"errors"
	"fmt"
	"testing"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _readPermissions lets a client read everything but data sources.
var _readPermissions = Permissions{
	Documents:   AccessRead,
	Tags:        AccessRead,
	Variables:   AccessRead,
	Hooks:       AccessRead,
	DataSources: AccessOff,
}

func Test_Access_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Access Access
		Err    error
	}{
		"Empty":   {Err: ErrInvalidAccess},
		"Unknown": {Access: "admin", Err: ErrInvalidAccess},
		"Off":     {Access: AccessOff},
		"Read":    {Access: AccessRead},
		"Write":   {Access: AccessWrite},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Access.Validate())
		})
	}
}

func Test_Access_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := AccessWrite.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "write", string(text))
}

func Test_Access_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Access Access
	}{
		"Unknown is kept":   {Text: "admin", Access: "admin"},
		"Known":             {Text: "read", Access: AccessRead},
		"Padded upper case": {Text: " WRITE ", Access: AccessWrite},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var a Access

			require.NoError(t, a.UnmarshalText([]byte(c.Text)))
			assert.Equal(t, c.Access, a)
		})
	}
}

func Test_Permissions_Validate(t *testing.T) {
	t.Parallel()

	// with returns the read permissions changed by fn.
	with := func(fn func(*Permissions)) Permissions {
		p := _readPermissions
		fn(&p)

		return p
	}

	cc := map[string]struct {
		Permissions Permissions
		Err         error
	}{
		"Missing category": {
			Permissions: with(func(p *Permissions) { p.Hooks = "" }),
			Err:         ErrInvalidAccess,
		},
		"Missing data sources": {
			Permissions: with(func(p *Permissions) { p.DataSources = "" }),
			Err:         ErrInvalidAccess,
		},
		"Documents off": {
			Permissions: with(func(p *Permissions) { p.Documents = AccessOff }),
			Err:         ErrInvalidAccess,
		},
		"Tags off": {
			Permissions: with(func(p *Permissions) { p.Tags = AccessOff }),
			Err:         ErrInvalidAccess,
		},
		"Data sources write": {
			Permissions: with(func(p *Permissions) {
				p.Documents = AccessWrite
				p.DataSources = AccessWrite
			}),
			Err: ErrInvalidAccess,
		},
		"Tags write without documents write": {
			Permissions: with(func(p *Permissions) { p.Tags = AccessWrite }),
			Err:         ErrDocumentWriteRequired,
		},
		"Variables write without documents write": {
			Permissions: with(func(p *Permissions) { p.Variables = AccessWrite }),
			Err:         ErrDocumentWriteRequired,
		},
		"Hooks write without documents write": {
			Permissions: with(func(p *Permissions) { p.Hooks = AccessWrite }),
			Err:         ErrDocumentWriteRequired,
		},
		"Successful validation of read": {
			Permissions: _readPermissions,
		},
		"Successful validation of documents write alone": {
			Permissions: with(func(p *Permissions) { p.Documents = AccessWrite }),
		},
		"Successful validation of everything": {
			Permissions: Permissions{
				Documents:   AccessWrite,
				Tags:        AccessWrite,
				Variables:   AccessWrite,
				Hooks:       AccessWrite,
				DataSources: AccessRead,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Permissions.Validate())
		})
	}
}

func Test_Permissions_Allows(t *testing.T) {
	t.Parallel()

	permissions := Permissions{
		Documents:   AccessWrite,
		Tags:        AccessRead,
		DataSources: AccessOff,
	}

	cc := map[string]struct {
		Tool   Tool
		Result bool
	}{
		"Read with write access":  {Tool: Tool{Category: CategoryDocuments}, Result: true},
		"Write with write access": {Tool: Tool{Category: CategoryDocuments, Write: true}, Result: true},
		"Read with read access":   {Tool: Tool{Category: CategoryTags}, Result: true},
		"Write with read access":  {Tool: Tool{Category: CategoryTags, Write: true}},
		"Read with access off":    {Tool: Tool{Category: CategoryDataSources}},
		"Write with access off":   {Tool: Tool{Category: CategoryDataSources, Write: true}},
		"Missing access":          {Tool: Tool{Category: CategoryHooks}},
		"Unknown category":        {Tool: Tool{Category: "unknown"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, permissions.Allows(c.Tool))
		})
	}
}

func Test_Permissions_access(t *testing.T) {
	t.Parallel()

	// every category has its own value, so a mixed up one shows.
	permissions := Permissions{
		Documents:   "1",
		Tags:        "2",
		Variables:   "3",
		Hooks:       "4",
		DataSources: "5",
	}

	assert.Equal(t, Access("1"), permissions.access(CategoryDocuments))
	assert.Equal(t, Access("2"), permissions.access(CategoryTags))
	assert.Equal(t, Access("3"), permissions.access(CategoryVariables))
	assert.Equal(t, Access("4"), permissions.access(CategoryHooks))
	assert.Equal(t, Access("5"), permissions.access(CategoryDataSources))
	assert.Equal(t, AccessOff, permissions.access("unknown"))
}

func Test_Permissions_Value(t *testing.T) {
	t.Parallel()

	v, err := _readPermissions.Value()
	require.NoError(t, err)

	assert.JSONEq(
		t,
		`{"documents":"read","tags":"read","variables":"read","hooks":"read","dataSources":"off"}`,
		string(v.([]byte)),
	)
}

func Test_Permissions_Scan(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Src    any
		Result Permissions
		Err    error
	}{
		"Invalid source type": {
			Src: 123,
			Err: errors.New("invalid permissions type"),
		},
		"Malformed JSON": {
			Src: []byte("{"),
			Err: assert.AnError,
		},
		"Invalid permissions": {
			Src: []byte("{}"),
			Err: fmt.Errorf("validating permissions: %w", ErrInvalidAccess),
		},
		"Successful scan of bytes": {
			Src:    []byte(`{"documents":"read","tags":"read","variables":"read","hooks":"read","dataSources":"off"}`),
			Result: _readPermissions,
		},
		"Successful scan of a string": {
			Src:    `{"documents":"read","tags":"read","variables":"read","hooks":"read","dataSources":"off"}`,
			Result: _readPermissions,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var p Permissions

			err := p.Scan(c.Src)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, p)
		})
	}
}
