package activity

import (
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Refs_addData(t *testing.T) {
	// count is the number of refs of each kind.
	type count struct {
		Documents, Branches, Tags, Teams, Comments, Threads int
	}

	team := Grant{Subject: SubjectRef{Type: access.SubjectGroup}}

	cc := map[string]struct {
		Data   any
		Result count
	}{
		"Nothing": {Data: &NoData{}},
		"Duplicated document": {
			Data:   &DocumentDuplicated{Source: null.ValueFrom(DocumentRef{})},
			Result: count{Documents: 1},
		},
		"Document moved to the top level": {Data: &DocumentMoved{TopLevel: true}},
		"Forked branch":                   {Data: &BranchForked{}, Result: count{Branches: 1}},
		"Merged branch":                   {Data: &BranchMerged{}, Result: count{Branches: 1}},
		"Tag":                             {Data: &TagChange{}, Result: count{Tags: 1}},
		"New comment":                     {Data: &CommentCreated{}, Result: count{Comments: 1, Threads: 1}},
		"Resolved comment":                {Data: &CommentChange{}, Result: count{Comments: 1}},
		"Reply":                           {Data: &CommentReplied{}, Result: count{Comments: 1}},
		"Detached comment":                {Data: &CommentDetached{}, Result: count{Comments: 1}},
		"Access rules": {
			Data: &AccessChange{
				Added:   []Grant{team, {}},
				Removed: []Grant{team},
				Changed: []GrantChange{{From: team, To: team}},
			},
			Result: count{Teams: 4},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var refs Refs

			refs.addData(c.Data)
			res := count{
				Documents: len(refs.Documents),
				Branches:  len(refs.Branches),
				Tags:      len(refs.Tags),
				Teams:     len(refs.Teams),
				Comments:  len(refs.Comments),
				Threads:   len(refs.Threads),
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Refs_addDocument(t *testing.T) {
	t.Parallel()

	ref := null.ValueFrom(DocumentRef{ID: xid.New()})

	var refs Refs

	refs.addDocument(&null.Value[DocumentRef]{})
	refs.addDocument(&ref)

	require.Len(t, refs.Documents, 1)
	assert.Same(t, &ref, refs.Documents[0])
}

func Test_Refs_addGrants(t *testing.T) {
	t.Parallel()

	grants := []Grant{
		{Subject: SubjectRef{Type: access.SubjectUser}},
		{Subject: SubjectRef{Type: access.SubjectGroup}},
	}

	var refs Refs

	refs.addGrants(grants)
	require.Len(t, refs.Teams, 1)
	assert.Same(t, &grants[1].Subject, refs.Teams[0])
}

func Test_Refs_addTeam(t *testing.T) {
	t.Parallel()

	user, team := SubjectRef{Type: access.SubjectUser}, SubjectRef{Type: access.SubjectGroup}

	var refs Refs

	refs.addTeam(&user)
	refs.addTeam(&team)

	require.Len(t, refs.Teams, 1)
	assert.Same(t, &team, refs.Teams[0])
}

func Test_Refs_HideDocuments(t *testing.T) {
	t.Parallel()

	visible, hidden := null.ValueFrom(DocumentRef{ID: xid.New()}), null.ValueFrom(DocumentRef{ID: xid.New()})
	id := visible.V.ID

	refs := Refs{Documents: []*null.Value[DocumentRef]{&visible, &hidden}}
	refs.HideDocuments([]xid.ID{id})

	assert.Equal(t, null.ValueFrom(DocumentRef{ID: id}), visible)
	assert.Equal(t, null.Value[DocumentRef]{}, hidden)
}

func Test_newTagRef(t *testing.T) {
	t.Parallel()

	id := xid.New()
	assert.Equal(
		t,
		TagRef{ID: id, Name: "Production", Color: "red"},
		newTagRef(tag.Tag{ID: id, TagName: "Production", Color: "red"}),
	)
}
