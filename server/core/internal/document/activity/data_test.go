package activity

import (
	"encoding/json"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_newHookCount(t *testing.T) {
	t.Parallel()

	stub := func(id xid.ID, settings string) hook.Hook {
		return hook.Hook{ID: xid.New(), CrossBranchID: id, Settings: processor.Settings(settings)}
	}

	same, updated, removed, added := xid.New(), xid.New(), xid.New(), xid.New()

	assert.Equal(t, HookCount{Added: 1, Updated: 1, Removed: 1}, newHookCount(
		[]hook.Hook{
			stub(same, `{"a":1,"b":2}`),
			stub(updated, `{"a":1}`),
			stub(removed, `{}`),
		},
		[]hook.Hook{
			stub(same, `{"b":2,"a":1}`),
			stub(updated, `{"a":2}`),
			stub(added, `{}`),
		},
	))
	assert.Equal(t, HookCount{}, newHookCount(nil, nil))
}

func Test_newHookRef(t *testing.T) {
	t.Parallel()

	h := hook.Hook{ID: xid.New(), Type: hook.TypeURLWatcher, Settings: processor.Settings(`{}`)}

	assert.Equal(t, HookRef{ID: h.ID, Type: h.Type, Settings: h.Settings}, newHookRef(h))
}

// Test_newData saves an entry of every type and reads it back.
func Test_newData(t *testing.T) {
	doc, other := testDoc(), testDoc()
	renamed := doc
	renamed.BranchName = "draft"
	h := hook.Hook{
		ID:       xid.New(),
		Type:     hook.TypeURLWatcher,
		Settings: processor.Settings(`{"a":1}`),
		Status:   processor.StatusActive,
	}
	changed := h
	changed.Settings = processor.Settings(`{"a":2}`)
	triggered := h
	triggered.Triggered = true
	failed := h
	failed.Status = processor.StatusUnreachableURL
	c := comment.Comment{ID: xid.New()}
	resolved := c
	resolved.Resolved = true
	rules := testRules(doc.ID)
	actor := document.SystemActor()

	rulesChanged, _ := NewAccessRulesChanged(actor, "org1", doc.ID, access.Rules{}, rules, map[string]string{"g1": "Writers"})
	rulesInherited, _ := NewAccessRulesChanged(actor, "org1", doc.ID, rules, access.Rules{}, nil)

	entries := []Entry{
		NewDocumentCreated(actor, doc),
		NewDocumentDuplicated(actor, doc, other.ID),
		newBranchEntry(actor, doc, TypeDocumentRenamed, &ValueChange{From: "a", To: "b"}),
		newBranchEntry(actor, doc, TypeDocumentIconChanged, &ValueChange{From: "a", To: "b"}),
		NewDocumentMoved(actor, "org1", doc.ID, null.ValueFrom(other.ID)),
		NewContentEdited(actor, doc, xid.New()),
		NewBranchForked(actor, doc, other),
		NewBranchUpdated(actor, doc, renamed)[0],
		newBranchEntry(actor, doc, TypeBranchProtected, &NoData{}),
		newBranchEntry(actor, doc, TypeBranchUnprotected, &NoData{}),
		NewBranchMerged(actor, doc, other, Merge{HooksAfter: []hook.Hook{h}}),
		NewBranchDeleted(actor, doc),
		NewReviewRequested(actor, doc, "user1", true),
		NewReviewWithdrawn(actor, doc, "user1", false),
		NewReviewApproved(actor, doc),
		NewReviewUnapproved(actor, doc),
		NewCommentReplied(actor, c, comment.Reply{ID: xid.New()}),
		NewCommentStatusChanged(actor, resolved),
		NewCommentStatusChanged(actor, c),
		NewCommentDetached(c, comment.LostEdit{Editors: []document.Actor{document.UserActor("user1")}}),
		NewHookCreated(actor, h, nil)[0],
		NewHookDeleted(actor, h),
		NewHookUpdated(document.UserActor("user1"), h, h, nil)[0],
		NewHookUpdated(document.UserActor("user1"), h, changed, nil)[0],
		newHookTransition(h, triggered, map[string]any{"title": "v2"})[0],
		newHookTransition(h, failed, nil)[0],
		newBranchEntry(actor, doc, TypeTagAssigned, &TagChange{Tag: TagRef{ID: xid.New(), Name: "a", Color: "red"}}),
		newBranchEntry(actor, doc, TypeTagUnassigned, &TagChange{Tag: TagRef{ID: xid.New(), Name: "a", Color: "red"}}),
		rulesChanged,
		rulesInherited,
	}

	for _, e := range entries {
		t.Run(string(e.Type), func(t *testing.T) {
			t.Parallel()

			raw, err := json.Marshal(e.Data)
			require.NoError(t, err)

			data := newData(e.Type)
			require.NoError(t, json.Unmarshal(raw, data))
			assert.Equal(t, e.Data, data)
		})
	}

	raw, err := json.Marshal(NewCommentCreated(actor, c).Data)
	require.NoError(t, err)

	data := newData(TypeCommentCreated)
	require.NoError(t, json.Unmarshal(raw, data))
	assert.Equal(t, &CommentCreated{Comment: CommentRef{ID: c.ID}}, data)

	// an entry of an unknown type is read without its data.
	assert.Equal(t, &NoData{}, newData("unknown"))
}

func Test_newAccessChange(t *testing.T) {
	docID := xid.New()
	names := map[string]string{"g1": "Writers"}
	user, team := newGrant(testRules(docID).Grants[0], names), newGrant(testRules(docID).Grants[1], names)

	promoted := testRules(docID)
	promoted.Grants[1].Role = access.RoleAdmin

	listed := testRules(docID)
	listed.Grants[1].Options = access.GroupOptions{MaintainerIDs: []string{"u3"}}

	hidden := testRules(docID)
	hidden.Everyone = access.RoleHidden

	cc := map[string]struct {
		Before access.Rules
		After  access.Rules
		Result AccessChange
	}{
		"Nothing changed": {
			Before: testRules(docID),
			After:  testRules(docID),
		},
		"First rules": {
			After: testRules(docID),
			Result: AccessChange{
				Everyone: null.ValueFrom(EveryoneChange{To: null.ValueFrom(access.RoleViewer)}),
				Added:    []Grant{user, team},
			},
		},
		"Rules cleared": {
			Before: testRules(docID),
			Result: AccessChange{
				Everyone: null.ValueFrom(EveryoneChange{From: null.ValueFrom(access.RoleViewer)}),
				Removed:  []Grant{user, team},
			},
		},
		"Another everyone role": {
			Before: testRules(docID),
			After:  hidden,
			Result: AccessChange{
				Everyone: null.ValueFrom(EveryoneChange{
					From: null.ValueFrom(access.RoleViewer),
					To:   null.ValueFrom(access.RoleHidden),
				}),
			},
		},
		"Another role": {
			Before: testRules(docID),
			After:  promoted,
			Result: AccessChange{
				Changed: []GrantChange{{From: team, To: newGrant(promoted.Grants[1], names)}},
			},
		},
		"Another maintainer": {
			Before: testRules(docID),
			After:  listed,
			Result: AccessChange{
				Changed: []GrantChange{{From: team, To: newGrant(listed.Grants[1], names)}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ac := newAccessChange(c.Before, c.After, names)

			assert.Equal(t, c.Result.Everyone, ac.Everyone)
			assert.ElementsMatch(t, c.Result.Added, ac.Added)
			assert.ElementsMatch(t, c.Result.Removed, ac.Removed)
			assert.ElementsMatch(t, c.Result.Changed, ac.Changed)

			// an empty list is sent as one.
			assert.NotNil(t, ac.Added)
			assert.NotNil(t, ac.Removed)
			assert.NotNil(t, ac.Changed)
		})
	}
}

func Test_newGrant(t *testing.T) {
	t.Parallel()

	grants := testRules(xid.New()).Grants
	names := map[string]string{"g1": "Writers"}

	assert.Equal(t, Grant{
		Subject:       SubjectRef{Type: access.SubjectUser, ID: "u1"},
		Role:          access.RoleAdmin,
		Maintainer:    true,
		MaintainerIDs: []string{},
	}, newGrant(grants[0], names))
	assert.Equal(t, Grant{
		Subject:       SubjectRef{Type: access.SubjectGroup, ID: "g1", Name: null.StringFrom("Writers")},
		Role:          access.RoleEditor,
		MaintainerIDs: []string{"u2"},
	}, newGrant(grants[1], names))
}
