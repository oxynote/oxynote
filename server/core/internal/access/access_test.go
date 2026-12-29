package access

import (
	"encoding/json"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func Test_Role_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role Role
		Err  error
	}{
		"Hidden":  {Role: RoleHidden},
		"Viewer":  {Role: RoleViewer},
		"Editor":  {Role: RoleEditor},
		"Admin":   {Role: RoleAdmin},
		"Unknown": {Role: "owner", Err: ErrInvalidRole},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Role.Validate())
		})
	}
}

func Test_Role_Allows(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role  Role
		Least Role
		Err   error
	}{
		"Hidden is not found":         {Role: RoleHidden, Least: RoleViewer, Err: errutil.ErrNotFound},
		"Viewer reaches viewer":       {Role: RoleViewer, Least: RoleViewer},
		"Viewer misses editor":        {Role: RoleViewer, Least: RoleEditor, Err: ErrInsufficientRole},
		"Editor reaches editor":       {Role: RoleEditor, Least: RoleEditor},
		"Editor misses admin":         {Role: RoleEditor, Least: RoleAdmin, Err: ErrInsufficientRole},
		"Admin reaches every role":    {Role: RoleAdmin, Least: RoleAdmin},
		"Unknown role reaches no one": {Role: "owner", Least: RoleViewer, Err: ErrInsufficientRole},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Role.Allows(c.Least))
		})
	}
}

func Test_Role_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := RoleEditor.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "editor", string(text))
}

func Test_Role_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Result Role
	}{
		"Known role with padding and capitals": {
			Text:   " Admin ",
			Result: RoleAdmin,
		},
		"Unknown role": {
			Text:   "owner",
			Result: "owner",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var r Role

			require.NoError(t, r.UnmarshalText([]byte(c.Text)))
			assert.Equal(t, c.Result, r)
		})
	}
}

func Test_SubjectType_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := SubjectGroup.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "group", string(text))
}

func Test_SubjectType_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Result SubjectType
	}{
		"Known type with padding and capitals": {
			Text:   " User ",
			Result: SubjectUser,
		},
		"Unknown type": {
			Text:   "team",
			Result: "team",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var st SubjectType

			require.NoError(t, st.UnmarshalText([]byte(c.Text)))
			assert.Equal(t, c.Result, st)
		})
	}
}

func Test_SubjectType_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Type SubjectType
		Err  error
	}{
		"User":    {Type: SubjectUser},
		"Group":   {Type: SubjectGroup},
		"Unknown": {Type: "team", Err: ErrInvalidSubject},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Type.Validate())
		})
	}
}

func Test_Subject_validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Subject Subject
		Err     error
	}{
		"User":              {Subject: Subject{Type: SubjectUser, ID: "user-1"}},
		"User without id":   {Subject: Subject{Type: SubjectUser}, Err: ErrInvalidSubject},
		"Group":             {Subject: Subject{Type: SubjectGroup, ID: xid.New().String()}},
		"Group with bad id": {Subject: Subject{Type: SubjectGroup, ID: "group-1"}, Err: ErrInvalidSubject},
		"Group without id":  {Subject: Subject{Type: SubjectGroup}, Err: ErrInvalidSubject},
		"Unknown type":      {Subject: Subject{Type: "team", ID: "user-1"}, Err: ErrInvalidSubject},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Subject.validate())
		})
	}
}

func Test_Grant_UnmarshalJSON(t *testing.T) {
	t.Parallel()

	groupID := xid.New().String()

	cc := map[string]struct {
		JSON  string
		Grant Grant
		Err   error
	}{
		"Invalid grant": {
			JSON: `{"subject":"user-1"}`,
			Err:  assert.AnError,
		},
		"Invalid group options": {
			JSON: `{"subject":{"type":"group","id":"` + groupID + `"},"options":{"maintainerIds":"user-2"}}`,
			Err:  assert.AnError,
		},
		"Options on a user grant": {
			JSON: `{"subject":{"type":"user","id":"user-1"},"options":{"maintainerIds":["user-2"]}}`,
			Err:  ErrNoOptions,
		},
		"User grant": {
			JSON:  `{"subject":{"type":"user","id":"user-1"},"role":"editor","maintainer":true}`,
			Grant: Grant{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleEditor, Maintainer: true},
		},
		"User grant with null options": {
			JSON:  `{"subject":{"type":"user","id":"user-1"},"role":"editor","options":null}`,
			Grant: Grant{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleEditor},
		},
		"Group grant without options": {
			JSON:  `{"subject":{"type":"group","id":"` + groupID + `"},"role":"editor"}`,
			Grant: Grant{Subject: Subject{Type: SubjectGroup, ID: groupID}, Role: RoleEditor},
		},
		"Group grant with options": {
			JSON: `{"subject":{"type":"group","id":"` + groupID + `"},"role":"editor","options":{"maintainerIds":["user-2"]}}`,
			Grant: Grant{
				Subject: Subject{Type: SubjectGroup, ID: groupID},
				Role:    RoleEditor,
				Options: GroupOptions{MaintainerIDs: []string{"user-2"}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var g Grant

			err := json.Unmarshal([]byte(c.JSON), &g)
			testutil.AssertEqualError(t, c.Err, err)

			if c.Err != nil {
				return
			}

			assert.Equal(t, c.Grant, g)
		})
	}
}

func Test_Grant_validate(t *testing.T) {
	t.Parallel()

	user := Subject{Type: SubjectUser, ID: "user-1"}
	group := Subject{Type: SubjectGroup, ID: xid.New().String()}

	cc := map[string]struct {
		Grant Grant
		Err   error
	}{
		"Unknown role":      {Grant: Grant{Subject: user, Role: "owner"}, Err: ErrInvalidRole},
		"Hidden role":       {Grant: Grant{Subject: user, Role: RoleHidden}, Err: ErrInvalidRole},
		"Invalid subject":   {Grant: Grant{Subject: Subject{Type: SubjectUser}, Role: RoleViewer}, Err: ErrInvalidSubject},
		"Viewer maintainer": {Grant: Grant{Subject: user, Role: RoleViewer, Maintainer: true}, Err: ErrViewerMaintainer},
		"Group options on a user grant": {
			Grant: Grant{Subject: user, Role: RoleEditor, Options: GroupOptions{}},
			Err:   ErrGroupMaintainers,
		},
		"Invalid group options": {
			Grant: Grant{Subject: group, Role: RoleEditor, Maintainer: true, Options: GroupOptions{MaintainerIDs: []string{"user-2"}}},
			Err:   ErrGroupMaintainers,
		},
		"Group options": {
			Grant: Grant{Subject: group, Role: RoleEditor, Options: GroupOptions{MaintainerIDs: []string{"user-2"}}},
		},
		"Viewer":               {Grant: Grant{Subject: user, Role: RoleViewer}},
		"Editor maintainer":    {Grant: Grant{Subject: user, Role: RoleEditor, Maintainer: true}},
		"Admin maintainer":     {Grant: Grant{Subject: user, Role: RoleAdmin, Maintainer: true}},
		"Admin not maintainer": {Grant: Grant{Subject: user, Role: RoleAdmin}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Grant.validate())
		})
	}
}

func Test_Grant_hasMaintainer(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Grant  Grant
		Result bool
	}{
		"No maintainer":                  {Grant: Grant{}},
		"Options without maintainers":    {Grant: Grant{Options: GroupOptions{}}},
		"Maintainer flag":                {Grant: Grant{Maintainer: true}, Result: true},
		"Options with listed maintainer": {Grant: Grant{Options: GroupOptions{MaintainerIDs: []string{"user-2"}}}, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Grant.hasMaintainer())
		})
	}
}

func Test_Grant_isHeld(t *testing.T) {
	t.Parallel()

	populated := map[string]bool{"group-1": true}

	assert.True(t, Grant{Subject: Subject{Type: SubjectUser, ID: "user-1"}}.isHeld(populated))
	assert.True(t, Grant{Subject: Subject{Type: SubjectGroup, ID: "group-1"}}.isHeld(populated))
	assert.False(t, Grant{Subject: Subject{Type: SubjectGroup, ID: "group-2"}}.isHeld(populated))
}

func Test_GroupOptions_Type(t *testing.T) {
	t.Parallel()

	assert.Equal(t, SubjectGroup, GroupOptions{}.Type())
}

func Test_GroupOptions_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Options GroupOptions
		Grant   Grant
		Err     error
	}{
		"Listed maintainers with the group flag": {
			Options: GroupOptions{MaintainerIDs: []string{"user-2"}},
			Grant:   Grant{Role: RoleEditor, Maintainer: true},
			Err:     ErrGroupMaintainers,
		},
		"Listed maintainers on a viewer grant": {
			Options: GroupOptions{MaintainerIDs: []string{"user-2"}},
			Grant:   Grant{Role: RoleViewer},
			Err:     ErrViewerMaintainer,
		},
		"Listed maintainer twice": {
			Options: GroupOptions{MaintainerIDs: []string{"user-2", "user-3", "user-2"}},
			Grant:   Grant{Role: RoleEditor},
			Err:     ErrGroupMaintainers,
		},
		"No listed maintainers": {
			Grant: Grant{Role: RoleViewer},
		},
		"Listed maintainers": {
			Options: GroupOptions{MaintainerIDs: []string{"user-3", "user-2"}},
			Grant:   Grant{Role: RoleEditor},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Options.Validate(c.Grant))
		})
	}
}

func Test_GroupOptions_HasMaintainers(t *testing.T) {
	t.Parallel()

	assert.False(t, GroupOptions{MaintainerIDs: []string{}}.HasMaintainers())
	assert.True(t, GroupOptions{MaintainerIDs: []string{"user-2"}}.HasMaintainers())
}

func Test_NewRules(t *testing.T) {
	t.Parallel()

	documentID := xid.New()
	admin := Grant{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleAdmin, Maintainer: true}

	cc := map[string]struct {
		Inp    RulesInput
		Result Rules
		Err    error
	}{
		"Invalid input": {
			Inp: RulesInput{Everyone: RoleEditor},
			Err: ErrNoAdmin,
		},
		"Valid input": {
			Inp: RulesInput{Everyone: RoleHidden, Grants: []Grant{admin}},
			Result: Rules{
				SourceDocumentID: documentID,
				Everyone:         RoleHidden,
				Grants:           []Grant{admin},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := NewRules(c.Inp, documentID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_CreatorRules(t *testing.T) {
	t.Parallel()

	documentID := xid.New()

	assert.Equal(t, Rules{
		SourceDocumentID: documentID,
		Everyone:         RoleEditor,
		Grants: []Grant{{
			Subject:    Subject{Type: SubjectUser, ID: "user-1"},
			Role:       RoleAdmin,
			Maintainer: true,
		}},
	}, CreatorRules(documentID, "user-1"))
}

func Test_Rules_RoleFor(t *testing.T) {
	t.Parallel()

	groupID := xid.New()
	caller := Caller{UserID: "user-1", GroupIDs: []xid.ID{groupID}}

	cc := map[string]struct {
		Rules  Rules
		Caller Caller
		Result Role
	}{
		"Owner under a hidden rule": {
			Rules:  Rules{Everyone: RoleHidden},
			Caller: Caller{UserID: "user-1", Owner: true},
			Result: RoleAdmin,
		},
		"Everyone only": {
			Rules:  Rules{Everyone: RoleViewer},
			Caller: caller,
			Result: RoleViewer,
		},
		"Person grant": {
			Rules: Rules{
				Everyone: RoleHidden,
				Grants:   []Grant{{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleEditor}},
			},
			Caller: caller,
			Result: RoleEditor,
		},
		"Group grant": {
			Rules: Rules{
				Everyone: RoleHidden,
				Grants:   []Grant{{Subject: Subject{Type: SubjectGroup, ID: groupID.String()}, Role: RoleViewer}},
			},
			Caller: caller,
			Result: RoleViewer,
		},
		"Grant of another member": {
			Rules: Rules{
				Everyone: RoleHidden,
				Grants: []Grant{
					{Subject: Subject{Type: SubjectUser, ID: "user-2"}, Role: RoleAdmin},
					{Subject: Subject{Type: SubjectGroup, ID: xid.New().String()}, Role: RoleAdmin},
				},
			},
			Caller: caller,
			Result: RoleHidden,
		},
		"Highest grant wins": {
			Rules: Rules{
				Everyone: RoleHidden,
				Grants: []Grant{
					{Subject: Subject{Type: SubjectGroup, ID: groupID.String()}, Role: RoleAdmin},
					{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleViewer},
				},
			},
			Caller: caller,
			Result: RoleAdmin,
		},
		"Grant below everyone": {
			Rules: Rules{
				Everyone: RoleEditor,
				Grants:   []Grant{{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleViewer}},
			},
			Caller: caller,
			Result: RoleEditor,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Rules.RoleFor(c.Caller))
		})
	}
}

func Test_Rules_HasAdmin(t *testing.T) {
	t.Parallel()

	user := Subject{Type: SubjectUser, ID: "user-1"}
	team := Subject{Type: SubjectGroup, ID: "group-1"}

	cc := map[string]struct {
		Rules     Rules
		Populated map[string]bool
		Result    bool
	}{
		"Everyone does not count":     {Rules: Rules{Everyone: RoleAdmin}},
		"Editor":                      {Rules: Rules{Grants: []Grant{{Subject: user, Role: RoleEditor, Maintainer: true}}}},
		"Admin group without members": {Rules: Rules{Grants: []Grant{{Subject: team, Role: RoleAdmin}}}},
		"Admin group with members": {
			Rules:     Rules{Grants: []Grant{{Subject: team, Role: RoleAdmin}}},
			Populated: map[string]bool{"group-1": true},
			Result:    true,
		},
		"Admin user": {Rules: Rules{Grants: []Grant{{Subject: user, Role: RoleAdmin}}}, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Rules.HasAdmin(c.Populated))
		})
	}
}

func Test_Rules_HasMaintainer(t *testing.T) {
	t.Parallel()

	user := Subject{Type: SubjectUser, ID: "user-1"}
	team := Subject{Type: SubjectGroup, ID: "group-1"}

	cc := map[string]struct {
		Rules     Rules
		Populated map[string]bool
		Result    bool
	}{
		"Admin":                            {Rules: Rules{Grants: []Grant{{Subject: user, Role: RoleAdmin}}}},
		"Maintainer group without members": {Rules: Rules{Grants: []Grant{{Subject: team, Role: RoleEditor, Maintainer: true}}}},
		"Maintainer group with members": {
			Rules:     Rules{Grants: []Grant{{Subject: team, Role: RoleEditor, Maintainer: true}}},
			Populated: map[string]bool{"group-1": true},
			Result:    true,
		},
		"Group that lists a maintainer": {
			Rules:     Rules{Grants: []Grant{{Subject: team, Role: RoleEditor, Options: GroupOptions{MaintainerIDs: []string{"user-1"}}}}},
			Populated: map[string]bool{"group-1": true},
			Result:    true,
		},
		"Maintainer user": {Rules: Rules{Grants: []Grant{{Subject: user, Role: RoleEditor, Maintainer: true}}}, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Rules.HasMaintainer(c.Populated))
		})
	}
}

func Test_Rules_AllowsView(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Rules Rules
		Err   error
	}{
		"Hidden": {Rules: Rules{Everyone: RoleHidden}, Err: errutil.ErrNotFound},
		"Viewer": {Rules: Rules{Everyone: RoleViewer}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Rules.AllowsView(Caller{UserID: "user-1"}))
		})
	}
}

func Test_Rules_CanManage(t *testing.T) {
	t.Parallel()

	rules := Rules{
		Everyone: RoleEditor,
		Grants:   []Grant{{Subject: Subject{Type: SubjectUser, ID: "user-2"}, Role: RoleAdmin}},
	}

	cc := map[string]struct {
		Caller Caller
		Result bool
	}{
		"Editor": {Caller: Caller{UserID: "user-1"}},
		"Admin":  {Caller: Caller{UserID: "user-2"}, Result: true},
		"Owner":  {Caller: Caller{UserID: "user-1", Owner: true}, Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, rules.CanManage(c.Caller))
		})
	}
}

func Test_Subtree_AllowsDelete(t *testing.T) {
	t.Parallel()

	admin := Rules{
		Everyone: RoleViewer,
		Grants:   []Grant{{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleAdmin}},
	}
	editor := Rules{Everyone: RoleEditor}
	viewer := Rules{Everyone: RoleViewer}
	hidden := Rules{Everyone: RoleHidden}

	cc := map[string]struct {
		Subtree Subtree
		Caller  Caller
		Err     error
	}{
		"Owner deletes anything": {
			Subtree: Subtree{CreatorIDs: []null.String{null.StringFrom("user-2")}, Rules: []Rules{editor}},
			Caller:  Caller{UserID: "user-1", Owner: true},
		},
		"Creator of every document": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("user-1"), null.StringFrom("user-1")},
				Rules:      []Rules{editor},
			},
			Caller: Caller{UserID: "user-1"},
		},
		"Admin of every document": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("user-2"), {}},
				Rules:      []Rules{admin, admin},
			},
			Caller: Caller{UserID: "user-1"},
		},
		"Creator of some documents and admin of others": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("user-1"), null.StringFrom("user-2")},
				Rules:      []Rules{admin, editor},
			},
			Caller: Caller{UserID: "user-1"},
			Err:    ErrRestrictedSubtree,
		},
		"Creator who can only view the root": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("user-1"), null.StringFrom("user-1")},
				Rules:      []Rules{viewer},
			},
			Caller: Caller{UserID: "user-1"},
			Err:    ErrRestrictedSubtree,
		},
		"Creator of a document hidden from them": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("user-1"), null.StringFrom("user-1")},
				Rules:      []Rules{editor, hidden},
			},
			Caller: Caller{UserID: "user-1"},
			Err:    ErrRestrictedSubtree,
		},
		"Creator who administers some documents and edits the rest": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("user-1"), null.StringFrom("user-1")},
				Rules:      []Rules{admin, editor},
			},
			Caller: Caller{UserID: "user-1"},
		},
		"Owner who can only view as a member": {
			Subtree: Subtree{CreatorIDs: []null.String{null.StringFrom("user-2")}, Rules: []Rules{viewer, hidden}},
			Caller:  Caller{UserID: "user-1", Owner: true},
		},
		"Document with an unknown creator": {
			Subtree: Subtree{
				CreatorIDs: []null.String{null.StringFrom("user-1"), {}},
				Rules:      []Rules{editor},
			},
			Caller: Caller{UserID: "user-1"},
			Err:    ErrRestrictedSubtree,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Subtree.AllowsDelete(c.Caller))
		})
	}
}

func Test_Index_RoleFor(t *testing.T) {
	t.Parallel()

	root, child, grandchild, open := xid.New(), xid.New(), xid.New(), xid.New()
	ix := Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			root:       {},
			child:      null.ValueFrom(root),
			grandchild: null.ValueFrom(child),
			open:       {},
		},
		Rules: map[xid.ID]Rules{
			root:  {Everyone: RoleHidden},
			child: {Everyone: RoleViewer},
		},
	}

	cycleA, cycleB := xid.New(), xid.New()

	cc := map[string]struct {
		Index  Index
		ID     xid.ID
		Caller Caller
		Result Role
	}{
		"Document outside the index": {
			ID:     xid.New(),
			Caller: Caller{UserID: "user-1", Owner: true},
			Result: RoleHidden,
		},
		"Document with its own rules": {
			ID:     root,
			Caller: Caller{UserID: "user-1"},
			Result: RoleHidden,
		},
		"Document that inherits from its nearest ancestor": {
			ID:     grandchild,
			Caller: Caller{UserID: "user-1"},
			Result: RoleViewer,
		},
		"Top-level document without rules": {
			ID:     open,
			Caller: Caller{UserID: "user-1"},
			Result: RoleHidden,
		},
		"Owner on a top-level document without rules": {
			ID:     open,
			Caller: Caller{UserID: "user-1", Owner: true},
			Result: RoleAdmin,
		},
		"Owner of the organization": {
			ID:     root,
			Caller: Caller{UserID: "user-1", Owner: true},
			Result: RoleAdmin,
		},
		"Chain as long as the index": {
			Index: Index{
				Parents: map[xid.ID]null.Value[xid.ID]{
					root:       {},
					child:      null.ValueFrom(root),
					grandchild: null.ValueFrom(child),
				},
				Rules: map[xid.ID]Rules{
					root: {SourceDocumentID: root, Everyone: RoleEditor},
				},
			},
			ID:     grandchild,
			Caller: Caller{UserID: "user-1"},
			Result: RoleEditor,
		},
		"Document in a parent cycle": {
			Index: Index{Parents: map[xid.ID]null.Value[xid.ID]{
				cycleA: null.ValueFrom(cycleB),
				cycleB: null.ValueFrom(cycleA),
			}},
			ID:     cycleA,
			Caller: Caller{UserID: "user-1", Owner: true},
			Result: RoleHidden,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Index.Parents == nil {
				c.Index = ix
			}

			assert.Equal(t, c.Result, c.Index.RoleFor(c.ID, c.Caller))
		})
	}
}

func Test_Index_Viewable(t *testing.T) {
	t.Parallel()

	root, child, hidden := xid.New(), xid.New(), xid.New()
	ix := Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			root:   {},
			child:  null.ValueFrom(root),
			hidden: {},
		},
		Rules: map[xid.ID]Rules{
			root:   {Everyone: RoleViewer},
			hidden: {Everyone: RoleHidden},
		},
	}

	cc := map[string]struct {
		Caller  Caller
		Visible []xid.ID
		Hidden  []xid.ID
	}{
		"Member": {
			Caller:  Caller{UserID: "user-1"},
			Visible: []xid.ID{root, child},
			Hidden:  []xid.ID{hidden},
		},
		"Owner of the organization": {
			Caller:  Caller{UserID: "user-1", Owner: true},
			Visible: []xid.ID{root, child, hidden},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			visible, hidden := ix.Viewable(c.Caller)
			assert.ElementsMatch(t, c.Visible, visible)
			assert.ElementsMatch(t, c.Hidden, hidden)
		})
	}
}

func Test_Index_Shown(t *testing.T) {
	t.Parallel()

	groupID := xid.New()
	root, child, grandchild, sibling, hidden := xid.New(), xid.New(), xid.New(), xid.New(), xid.New()

	// only the grandchild is shared with the group, so its two hidden
	// ancestors become placeholders. The hidden page and its sibling
	// under the root show nothing.
	ix := Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			root:       {},
			child:      null.ValueFrom(root),
			grandchild: null.ValueFrom(child),
			sibling:    null.ValueFrom(root),
			hidden:     {},
		},
		Rules: map[xid.ID]Rules{
			root: {Everyone: RoleHidden},
			grandchild: {
				Everyone: RoleHidden,
				Grants: []Grant{{
					Subject: Subject{Type: SubjectGroup, ID: groupID.String()},
					Role:    RoleEditor,
				}},
			},
			hidden: {Everyone: RoleHidden},
		},
	}

	cycleA, cycleB, cycleChild, closedA, closedB := xid.New(), xid.New(), xid.New(), xid.New(), xid.New()

	cc := map[string]struct {
		Index  Index
		Caller Caller
		Result map[xid.ID]Role
	}{
		"Member without access": {
			Caller: Caller{UserID: "user-1"},
			Result: map[xid.ID]Role{},
		},
		"Member granted a deep document through a group": {
			Caller: Caller{UserID: "user-1", GroupIDs: []xid.ID{groupID}},
			Result: map[xid.ID]Role{
				root:       RoleHidden,
				child:      RoleHidden,
				grandchild: RoleEditor,
			},
		},
		"Owner of the organization": {
			Caller: Caller{UserID: "user-1", Owner: true},
			Result: map[xid.ID]Role{
				root:       RoleAdmin,
				child:      RoleAdmin,
				grandchild: RoleAdmin,
				sibling:    RoleAdmin,
				hidden:     RoleAdmin,
			},
		},
		// the cycle with rules is shown, and the walk up from its child
		// stops once it comes round again. The cycle without rules is
		// hidden.
		"Documents in parent cycles": {
			Index: Index{
				Parents: map[xid.ID]null.Value[xid.ID]{
					cycleA:     null.ValueFrom(cycleB),
					cycleB:     null.ValueFrom(cycleA),
					cycleChild: null.ValueFrom(cycleB),
					closedA:    null.ValueFrom(closedB),
					closedB:    null.ValueFrom(closedA),
				},
				Rules: map[xid.ID]Rules{
					cycleA: {Everyone: RoleViewer},
				},
			},
			Caller: Caller{UserID: "user-1"},
			Result: map[xid.ID]Role{
				cycleA:     RoleViewer,
				cycleB:     RoleViewer,
				cycleChild: RoleViewer,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Index.Parents == nil {
				c.Index = ix
			}

			assert.Equal(t, c.Result, c.Index.Shown(c.Caller))
		})
	}
}

func Benchmark_Index_Shown(b *testing.B) {
	// 1,000 top-level documents with 9 children each. Everyone can view
	// one in ten, and the rest are hidden.
	ix := Index{
		Parents: make(map[xid.ID]null.Value[xid.ID], 10_000),
		Rules:   make(map[xid.ID]Rules, 1_000),
	}

	for i := range 1_000 {
		root := xid.New()
		ix.Parents[root] = null.Value[xid.ID]{}
		ix.Rules[root] = Rules{Everyone: RoleHidden}

		if i%10 == 0 {
			ix.Rules[root] = Rules{Everyone: RoleViewer}
		}

		for range 9 {
			ix.Parents[xid.New()] = null.ValueFrom(root)
		}
	}

	caller := Caller{UserID: "user-1"}

	for b.Loop() {
		ix.Shown(caller)
	}
}

func Test_NewCaller(t *testing.T) {
	t.Parallel()

	groupIDs := []xid.ID{xid.New()}

	cc := map[string]struct {
		Role   org.Role
		Result Caller
	}{
		"Organization owner": {
			Role:   org.RoleOwner,
			Result: Caller{UserID: "user-1", GroupIDs: groupIDs, Owner: true},
		},
		"Organization member": {
			Role:   org.RoleMember,
			Result: Caller{UserID: "user-1", GroupIDs: groupIDs},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, NewCaller("user-1", groupIDs, c.Role))
		})
	}
}

func Test_Caller_isSubject(t *testing.T) {
	t.Parallel()

	groupID := xid.New()
	caller := Caller{UserID: "user-1", GroupIDs: []xid.ID{groupID}}

	cc := map[string]struct {
		Subject Subject
		Result  bool
	}{
		"Own user":     {Subject: Subject{Type: SubjectUser, ID: "user-1"}, Result: true},
		"Other user":   {Subject: Subject{Type: SubjectUser, ID: "user-2"}},
		"Own group":    {Subject: Subject{Type: SubjectGroup, ID: groupID.String()}, Result: true},
		"Other group":  {Subject: Subject{Type: SubjectGroup, ID: xid.New().String()}},
		"Unknown type": {Subject: Subject{Type: "team", ID: "user-1"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, caller.isSubject(c.Subject))
		})
	}
}

func Test_RulesInput_Validate(t *testing.T) {
	t.Parallel()

	admin := Grant{Subject: Subject{Type: SubjectUser, ID: "user-1"}, Role: RoleAdmin, Maintainer: true}
	group := Grant{Subject: Subject{Type: SubjectGroup, ID: xid.New().String()}, Role: RoleViewer}

	cc := map[string]struct {
		Inp RulesInput
		Err error
	}{
		"Unknown everyone role": {
			Inp: RulesInput{Everyone: "owner", Grants: []Grant{admin}},
			Err: ErrInvalidRole,
		},
		"Admin as everyone": {
			Inp: RulesInput{Everyone: RoleAdmin, Grants: []Grant{admin}},
			Err: ErrInvalidRole,
		},
		"Invalid grant": {
			Inp: RulesInput{Everyone: RoleHidden, Grants: []Grant{admin, {Subject: group.Subject, Role: RoleHidden}}},
			Err: ErrInvalidRole,
		},
		"Duplicate subject": {
			Inp: RulesInput{Everyone: RoleHidden, Grants: []Grant{admin, group, group}},
			Err: ErrDuplicateSubject,
		},
		"No grants": {
			Inp: RulesInput{Everyone: RoleEditor},
			Err: ErrNoAdmin,
		},
		"No admin": {
			Inp: RulesInput{
				Everyone: RoleEditor,
				Grants:   []Grant{{Subject: admin.Subject, Role: RoleEditor, Maintainer: true}},
			},
			Err: ErrNoAdmin,
		},
		"No maintainer": {
			Inp: RulesInput{
				Everyone: RoleEditor,
				Grants:   []Grant{{Subject: admin.Subject, Role: RoleAdmin}},
			},
			Err: ErrNoMaintainer,
		},
		"Maintainer listed on a group grant": {
			Inp: RulesInput{
				Everyone: RoleViewer,
				Grants: []Grant{
					{Subject: admin.Subject, Role: RoleAdmin},
					{Subject: group.Subject, Role: RoleEditor, Options: GroupOptions{MaintainerIDs: []string{"user-2"}}},
				},
			},
		},
		"Admin and maintainer in different grants": {
			Inp: RulesInput{
				Everyone: RoleViewer,
				Grants: []Grant{
					{Subject: admin.Subject, Role: RoleAdmin},
					{Subject: group.Subject, Role: RoleEditor, Maintainer: true},
				},
			},
		},
		"Valid rules": {
			Inp: RulesInput{Everyone: RoleHidden, Grants: []Grant{admin, group}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Inp.Validate())
		})
	}
}
