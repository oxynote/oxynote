package access

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Resources(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []Resource{ResourceTags, ResourceVariables, ResourceDataSources}, Resources())
}

func Test_Resource_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Resource Resource
		Err      error
	}{
		"Tags":         {Resource: ResourceTags},
		"Variables":    {Resource: ResourceVariables},
		"Data sources": {Resource: ResourceDataSources},
		"Unknown":      {Resource: "documents", Err: ErrInvalidResource},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Resource.Validate())
		})
	}
}

func Test_Resource_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := ResourceDataSources.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "data-sources", string(text))
}

func Test_Resource_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Result Resource
	}{
		"Known resource with padding and capitals": {
			Text:   " Tags ",
			Result: ResourceTags,
		},
		"Unknown resource": {
			Text:   "documents",
			Result: "documents",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res Resource

			require.NoError(t, res.UnmarshalText([]byte(c.Text)))
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_NewManagers(t *testing.T) {
	t.Parallel()

	user := Subject{Type: SubjectUser, ID: "user-1"}

	cc := map[string]struct {
		Inp      ManagersInput
		Resource Resource
		Result   Managers
		Err      error
	}{
		"Invalid resource": {
			Inp:      ManagersInput{Managers: []Subject{user}},
			Resource: "documents",
			Err:      ErrInvalidResource,
		},
		"Invalid input": {
			Inp:      ManagersInput{Managers: []Subject{user, user}},
			Resource: ResourceTags,
			Err:      ErrDuplicateManager,
		},
		"Valid input": {
			Inp:      ManagersInput{Managers: []Subject{user}},
			Resource: ResourceTags,
			Result: Managers{
				Resource: ResourceTags,
				Subjects: []Subject{user},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewManagers(c.Inp, c.Resource)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Managers_CanEdit(t *testing.T) {
	t.Parallel()

	groupID := xid.New()
	managers := Managers{
		Resource: ResourceTags,
		Subjects: []Subject{
			{Type: SubjectUser, ID: "user-2"},
			{Type: SubjectGroup, ID: groupID.String()},
		},
	}

	cc := map[string]struct {
		Caller Caller
		Result bool
	}{
		"Not listed":        {Caller: Caller{UserID: "user-1"}},
		"Listed user":       {Caller: Caller{UserID: "user-2"}, Result: true},
		"Member of a group": {Caller: Caller{UserID: "user-1", GroupIDs: []xid.ID{groupID}}, Result: true},
		"Owner not listed":  {Caller: Caller{UserID: "user-1", Owner: true}, Result: true},
		"Group not listed":  {Caller: Caller{UserID: "user-1", GroupIDs: []xid.ID{xid.New()}}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, managers.CanEdit(c.Caller))
		})
	}
}

func Test_ManagersInput_Validate(t *testing.T) {
	t.Parallel()

	user := Subject{Type: SubjectUser, ID: "user-1"}
	group := Subject{Type: SubjectGroup, ID: xid.New().String()}

	cc := map[string]struct {
		Inp ManagersInput
		Err error
	}{
		"No managers": {
			Inp: ManagersInput{},
		},
		"Invalid subject": {
			Inp: ManagersInput{Managers: []Subject{{Type: SubjectGroup, ID: "not-an-id"}}},
			Err: ErrInvalidManager,
		},
		"Duplicate subject": {
			Inp: ManagersInput{Managers: []Subject{group, user, group}},
			Err: ErrDuplicateManager,
		},
		"Valid managers": {
			Inp: ManagersInput{Managers: []Subject{user, group}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Inp.Validate())
		})
	}
}
