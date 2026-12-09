package org

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Role_Allows(t *testing.T) {
	cc := map[string]struct {
		Role  Role
		Least Role
		Err   error
	}{
		"Owner allows owner":             {Role: RoleOwner, Least: RoleOwner},
		"Owner allows member":            {Role: RoleOwner, Least: RoleMember},
		"Member refuses owner":           {Role: RoleMember, Least: RoleOwner, Err: ErrForbidden},
		"Member allows member":           {Role: RoleMember, Least: RoleMember},
		"Unknown role refuses all":       {Role: "admin", Least: RoleMember, Err: ErrForbidden},
		"Empty role refuses all":         {Role: "", Least: RoleMember, Err: ErrForbidden},
		"Unknown least role refuses all": {Role: RoleOwner, Least: "admin", Err: ErrForbidden},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Role.Allows(c.Least))
		})
	}
}

func Test_Role_AtLeast(t *testing.T) {
	cc := map[string]struct {
		Role   Role
		Least  Role
		Result bool
	}{
		"Member reaches member":   {Role: RoleMember, Least: RoleMember, Result: true},
		"Member misses owner":     {Role: RoleMember, Least: RoleOwner},
		"Owner reaches member":    {Role: RoleOwner, Least: RoleMember, Result: true},
		"Unknown role misses all": {Role: "admin", Least: RoleMember},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Role.AtLeast(c.Least))
		})
	}
}

func Test_Role_MarshalText(t *testing.T) {
	t.Parallel()

	res, err := RoleMember.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, []byte("member"), res)
}

func Test_Role_UnmarshalText(t *testing.T) {
	cc := map[string]struct {
		Text   string
		Result Role
	}{
		"Known role":             {Text: "member", Result: RoleMember},
		"Trimmed and lowercased": {Text: " Owner ", Result: RoleOwner},
		"Unknown role is kept":   {Text: "admin", Result: "admin"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res Role

			require.NoError(t, res.UnmarshalText([]byte(c.Text)))
			assert.Equal(t, c.Result, res)
		})
	}
}
