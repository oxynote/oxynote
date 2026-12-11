package group

import (
	"strings"
	"testing"
	"time"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_NewGroup(t *testing.T) {
	cc := map[string]struct {
		Inp    Input
		Result Group
		Err    error
	}{
		"Empty name": {
			Inp: Input{Name: "   "},
			Err: ErrInvalidGroupName,
		},
		"Name too long": {
			Inp: Input{Name: strings.Repeat("a", 65)},
			Err: ErrGroupNameTooLong,
		},
		"Successful creation": {
			Inp: Input{Name: "  Writers  "},
			Result: Group{
				OrganizationID: "org1",
				Name:           "Writers",
				UserIDs:        []string{},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewGroup(c.Inp, "org1")
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.False(t, res.ID.IsZero())
			assert.False(t, res.CreatedAt.IsZero())
			assert.Equal(t, res.CreatedAt, res.UpdatedAt)
			testutil.AssertFilterEqual(t, c.Result, res, xid.ID{}, time.Time{})
		})
	}
}

func Test_Group_ApplyUpdate(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	grp := Group{
		ID:             xid.New(),
		OrganizationID: "org1",
		Name:           "Writers",
		UserIDs:        []string{"u1"},
		CreatedAt:      created,
		UpdatedAt:      created,
	}

	cc := map[string]struct {
		Inp    Input
		Result Group
		Err    error
	}{
		"Empty name": {
			Inp: Input{Name: ""},
			Err: ErrInvalidGroupName,
		},
		"Name too long": {
			Inp: Input{Name: strings.Repeat("a", 65)},
			Err: ErrGroupNameTooLong,
		},
		"Successful rename": {
			Inp: Input{Name: " Editors "},
			Result: Group{
				ID:             grp.ID,
				OrganizationID: "org1",
				Name:           "Editors",
				UserIDs:        []string{"u1"},
				CreatedAt:      created,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := grp.ApplyUpdate(c.Inp)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.True(t, res.UpdatedAt.After(created))
			assert.Equal(t, "Writers", grp.Name)

			res.UpdatedAt = time.Time{}
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Input_Validate(t *testing.T) {
	cc := map[string]struct {
		Inp Input
		Err error
	}{
		"Empty name": {
			Inp: Input{Name: " "},
			Err: ErrInvalidGroupName,
		},
		"Name too long": {
			Inp: Input{Name: strings.Repeat("é", 65)},
			Err: ErrGroupNameTooLong,
		},
		"Longest name": {
			Inp: Input{Name: strings.Repeat("é", 64)},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Inp.Validate())
		})
	}
}

func Test_Input_sanitize(t *testing.T) {
	assert.Equal(t, Input{Name: "Writers"}, Input{Name: "\t Writers \n"}.sanitize())
}

func Test_MembersInput_Users(t *testing.T) {
	cc := map[string]struct {
		Inp    MembersInput
		Result []string
	}{
		"No users": {
			Inp:    MembersInput{},
			Result: nil,
		},
		"Repeated users": {
			Inp:    MembersInput{UserIDs: []string{"u2", "u1", "u2"}},
			Result: []string{"u1", "u2"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			inp := c.Inp
			assert.Equal(t, c.Result, inp.Users())
			assert.Equal(t, c.Inp, inp)
		})
	}
}

func Test_ImageFolder(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "organizations/org1/access-groups/images", ImageFolder("org1"))
}

func Test_ImagePath(t *testing.T) {
	t.Parallel()

	id := xid.New()

	assert.Equal(t, "/api/access-groups/"+id.String()+"/image", ImagePath(id))
}
