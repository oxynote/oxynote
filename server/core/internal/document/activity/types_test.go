package activity

import (
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Category_Validate(t *testing.T) {
	cc := map[string]struct {
		Category Category
		Err      error
	}{
		"Empty":    {Err: ErrInvalidCategory},
		"Unknown":  {Category: "edit", Err: ErrInvalidCategory},
		"Document": {Category: CategoryDocument},
		"Content":  {Category: CategoryContent},
		"Branch":   {Category: CategoryBranch},
		"Review":   {Category: CategoryReview},
		"Comment":  {Category: CategoryComment},
		"Hook":     {Category: CategoryHook},
		"Tag":      {Category: CategoryTag},
		"Access":   {Category: CategoryAccess},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Category.Validate())
		})
	}
}

func Test_Category_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := CategoryComment.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "comment", string(text))
}

func Test_Category_UnmarshalText(t *testing.T) {
	cc := map[string]struct {
		Text     string
		Category Category
		Err      error
	}{
		"Unknown is kept":   {Text: "edit", Category: "edit"},
		"Known":             {Text: "comment", Category: CategoryComment},
		"Padded upper case": {Text: " REVIEW ", Category: CategoryReview},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var cat Category

			err := cat.UnmarshalText([]byte(c.Text))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Category, cat)
		})
	}
}

func Test_Type_Category(t *testing.T) {
	cc := map[string]struct {
		Type   Type
		Result Category
	}{
		"Document": {Type: TypeDocumentMoved, Result: CategoryDocument},
		"Content":  {Type: TypeContentEdited, Result: CategoryContent},
		"Branch":   {Type: TypeBranchMerged, Result: CategoryBranch},
		"Review":   {Type: TypeReviewApproved, Result: CategoryReview},
		"Comment":  {Type: TypeCommentDetached, Result: CategoryComment},
		"Hook":     {Type: TypeHookNeedsAttention, Result: CategoryHook},
		"Tag":      {Type: TypeTagUnassigned, Result: CategoryTag},
		"Access":   {Type: TypeAccessRulesInherited, Result: CategoryAccess},
		"Unknown":  {Type: "comment.liked"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Type.Category())
		})
	}
}

func Test_NewContentEdited(t *testing.T) {
	t.Parallel()

	doc := testDoc()
	versionID := xid.New()
	at := timeutil.Now().Add(-time.Hour)

	e := NewContentEdited(document.UserActor("user1"), doc, versionID, at)

	assert.Equal(t, TypeContentEdited, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: doc.BranchID}), e.Branch)
	assert.Equal(t, &ContentEdited{FirstVersionID: versionID, LastVersionID: versionID}, e.Data)
	assert.Equal(t, at, e.CreatedAt)
}

// stamped returns the wanted entry with the id and the time the
// constructor made, so the rest of the entry can be compared whole.
func stamped(t *testing.T, want, got Entry) Entry {
	t.Helper()

	assert.False(t, got.ID.IsNil())
	assert.WithinDuration(t, timeutil.Now(), got.CreatedAt, time.Minute)

	want.ID = got.ID
	want.CreatedAt = got.CreatedAt
	want.UpdatedAt = got.CreatedAt

	return want
}

// testDoc returns a document on a branch of its own.
func testDoc() document.Document {
	return document.Document{
		BranchID:       xid.New(),
		BranchName:     "main",
		ID:             xid.New(),
		OrganizationID: "org1",
	}
}

func Test_NewDocumentCreated(t *testing.T) {
	t.Parallel()

	doc := testDoc()
	e := NewDocumentCreated(document.UserActor("user1"), doc)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		Actor:          document.UserActor("user1"),
		Type:           TypeDocumentCreated,
		Data:           &NoData{},
	}, e), e)
}

func Test_NewDocumentDuplicated(t *testing.T) {
	t.Parallel()

	sourceID := xid.New()
	e := NewDocumentDuplicated(document.UserActor("user1"), testDoc(), sourceID)

	assert.Equal(t, TypeDocumentDuplicated, e.Type)
	assert.False(t, e.Branch.Valid)
	assert.Equal(t, &DocumentDuplicated{Source: null.ValueFrom(DocumentRef{ID: sourceID})}, e.Data)
}

func Test_NewDocumentMoved(t *testing.T) {
	docID, parentID := xid.New(), xid.New()

	cc := map[string]struct {
		ParentID null.Value[xid.ID]
		Result   *DocumentMoved
	}{
		"To the top level": {
			Result: &DocumentMoved{TopLevel: true},
		},
		"Under a parent": {
			ParentID: null.ValueFrom(parentID),
			Result:   &DocumentMoved{Parent: null.ValueFrom(DocumentRef{ID: parentID})},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			e := NewDocumentMoved(document.UserActor("user1"), "org1", docID, c.ParentID)

			assert.Equal(t, stamped(t, Entry{
				OrganizationID: "org1",
				DocumentID:     docID,
				Actor:          document.UserActor("user1"),
				Type:           TypeDocumentMoved,
				Data:           c.Result,
			}, e), e)
		})
	}
}

func Test_NewPersistActivity(t *testing.T) {
	before := testDoc()
	before.DocumentName = "Doc"
	before.Content = document.RootBlock{Type: document.BlockNodeDoc}

	edited := before
	edited.Content = document.RootBlock{
		Type:    document.BlockNodeDoc,
		Content: []document.Block{{Type: document.BlockNodeParagraph}},
	}

	renamed := before
	renamed.DocumentName = "Renamed"

	both := edited
	both.DocumentName = "Renamed"

	iconChanged := before
	iconChanged.Icon = "lucide:book"

	retitled := renamed
	retitled.Icon = "lucide:book"

	user1 := document.UserActor("user1")
	mcp2 := document.Actor{Kind: document.ActorKindMCP, UserID: null.StringFrom("user2")}
	editors := []document.Actor{user1, mcp2}

	cc := map[string]struct {
		After   document.Document
		Input   document.UpdateInput
		Editors []document.Actor
		Types   []Type
		Actors  []document.Actor
	}{
		"System persist": {
			After: both,
			Input: document.UpdateInput{System: true, Editors: editors, Renamer: null.ValueFrom(user1)},
		},
		"Persist without editors or a renamer": {
			After: both,
			Input: document.UpdateInput{Authors: []string{"user1"}},
		},
		"Persist that changes nothing": {
			After: before,
			Input: document.UpdateInput{Editors: editors},
		},
		"Edit": {
			After:   edited,
			Input:   document.UpdateInput{Editors: editors},
			Editors: []document.Actor{document.UserActor("user1"), mcp2},
		},
		"Rename with no editors": {
			After:  renamed,
			Input:  document.UpdateInput{Renamer: null.ValueFrom(user1)},
			Types:  []Type{TypeDocumentRenamed},
			Actors: []document.Actor{document.UserActor("user1")},
		},
		"Rename by one while another edits": {
			After:   both,
			Input:   document.UpdateInput{Editors: []document.Actor{mcp2}, Renamer: null.ValueFrom(user1)},
			Editors: []document.Actor{mcp2},
			Types:   []Type{TypeDocumentRenamed},
			Actors:  []document.Actor{document.UserActor("user1")},
		},
		"Rename with no renamer": {
			After: renamed,
			Input: document.UpdateInput{Editors: editors},
		},
		"Icon change": {
			After:  iconChanged,
			Input:  document.UpdateInput{IconChanger: null.ValueFrom(mcp2)},
			Types:  []Type{TypeDocumentIconChanged},
			Actors: []document.Actor{mcp2},
		},
		"Rename by one and icon change by another": {
			After:  retitled,
			Input:  document.UpdateInput{Renamer: null.ValueFrom(user1), IconChanger: null.ValueFrom(mcp2)},
			Types:  []Type{TypeDocumentRenamed, TypeDocumentIconChanged},
			Actors: []document.Actor{document.UserActor("user1"), mcp2},
		},
		"Icon changer with an unchanged icon": {
			After: before,
			Input: document.UpdateInput{IconChanger: null.ValueFrom(mcp2)},
		},
		"Icon change with no changer": {
			After: iconChanged,
			Input: document.UpdateInput{Editors: editors},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			eds, entries := NewPersistActivity(before, c.After, c.Input)

			assert.Equal(t, c.Editors, eds)
			require.Len(t, entries, len(c.Types))

			for i, e := range entries {
				assert.Equal(t, c.Types[i], e.Type)
				assert.Equal(t, c.Actors[i], e.Actor)
				assert.Equal(t, null.ValueFrom(BranchRef{ID: before.BranchID}), e.Branch)

				if e.Type == TypeDocumentRenamed {
					assert.Equal(t, &ValueChange{From: before.DocumentName, To: c.After.DocumentName}, e.Data)
				} else {
					assert.Equal(t, &ValueChange{From: before.Icon, To: c.After.Icon}, e.Data)
				}
			}
		})
	}
}

func Test_NewBranchForked(t *testing.T) {
	t.Parallel()

	source := testDoc()
	fork := source
	fork.BranchID = xid.New()

	e := NewBranchForked(document.UserActor("user1"), source, fork)

	assert.Equal(t, TypeBranchForked, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: fork.BranchID}), e.Branch)
	assert.Equal(t, &BranchForked{Source: BranchRef{ID: source.BranchID}}, e.Data)
}

func Test_NewBranchMerged(t *testing.T) {
	t.Parallel()

	source := testDoc()
	target := source
	target.BranchID = xid.New()

	e := NewBranchMerged(document.UserActor("user1"), source, target, Merge{
		Reviewers: []document.BranchReviewer{
			{UserID: "user2", CurrentlyApproved: true},
			{UserID: "user3", PreviouslyApproved: true},
		},
		CommentsCleared: 2,
		HooksAfter:      []hook.Hook{{CrossBranchID: xid.New()}},
	})

	assert.Equal(t, TypeBranchMerged, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: target.BranchID}), e.Branch)
	assert.Equal(t, &BranchMerged{
		Source:          BranchRef{ID: source.BranchID},
		ApprovedBy:      []string{"user2"},
		CommentsCleared: 2,
		Hooks:           HookCount{Added: 1},
	}, e.Data)

	// no approvals are an empty list.
	e = NewBranchMerged(document.UserActor("user1"), source, target, Merge{})
	assert.Equal(t, []string{}, e.Data.(*BranchMerged).ApprovedBy)
}

func Test_NewBranchUpdated(t *testing.T) {
	before := testDoc()

	renamed := before
	renamed.BranchName = "draft"

	protected := before
	protected.Protected = true

	both := renamed
	both.Protected = true

	cc := map[string]struct {
		Before document.Document
		After  document.Document
		Types  []Type
	}{
		"No change":   {Before: before, After: before, Types: []Type{}},
		"Renamed":     {Before: before, After: renamed, Types: []Type{TypeBranchRenamed}},
		"Protected":   {Before: before, After: protected, Types: []Type{TypeBranchProtected}},
		"Unprotected": {Before: protected, After: before, Types: []Type{TypeBranchUnprotected}},
		"Renamed and protected": {
			Before: before,
			After:  both,
			Types:  []Type{TypeBranchRenamed, TypeBranchProtected},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			entries := NewBranchUpdated(document.UserActor("user1"), c.Before, c.After)

			types := make([]Type, 0, len(entries))
			for _, e := range entries {
				types = append(types, e.Type)

				if e.Type == TypeBranchRenamed {
					assert.Equal(t, &ValueChange{From: c.Before.BranchName, To: c.After.BranchName}, e.Data)
				}
			}

			assert.Equal(t, c.Types, types)
		})
	}
}

func Test_NewBranchDeleted(t *testing.T) {
	t.Parallel()

	doc := testDoc()
	e := NewBranchDeleted(document.UserActor("user1"), doc)

	assert.Equal(t, TypeBranchDeleted, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: doc.BranchID}), e.Branch)
	assert.Equal(t, &BranchDeleted{Name: "main"}, e.Data)
}

func Test_NewReviewerEntry(t *testing.T) {
	t.Parallel()

	doc := testDoc()
	e := NewReviewerEntry(document.UserActor("user1"), TypeReviewWithdrawn, doc, "user2", true)

	assert.Equal(t, TypeReviewWithdrawn, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: doc.BranchID}), e.Branch)
	assert.Equal(t, &ReviewerChange{ReviewerID: "user2", ApprovalReset: true}, e.Data)
}

func Test_NewReviewEntry(t *testing.T) {
	t.Parallel()

	doc := testDoc()
	e := NewReviewEntry(document.UserActor("user1"), TypeReviewApproved, doc)

	assert.Equal(t, TypeReviewApproved, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: doc.BranchID}), e.Branch)
	assert.Equal(t, &NoData{}, e.Data)
}

// testComment returns a comment of user1.
func testComment() comment.Comment {
	return comment.Comment{
		ID:             xid.New(),
		DocumentID:     xid.New(),
		OrganizationID: "org1",
		BranchID:       xid.New(),
		UserID:         null.StringFrom("user1"),
	}
}

func Test_NewCommentEntry(t *testing.T) {
	t.Parallel()

	c := testComment()
	e := NewCommentEntry(document.UserActor("user2"), TypeCommentResolved, c)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     c.DocumentID,
		Branch:         null.ValueFrom(BranchRef{ID: c.BranchID}),
		Actor:          document.UserActor("user2"),
		Type:           TypeCommentResolved,
		Data:           &CommentChange{Comment: CommentRef{ID: c.ID}},
	}, e), e)
}

func Test_NewCommentReplied(t *testing.T) {
	t.Parallel()

	c, r := testComment(), comment.Reply{ID: xid.New()}
	e := NewCommentReplied(document.UserActor("user2"), c, r)

	assert.Equal(t, TypeCommentReplied, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: c.BranchID}), e.Branch)
	assert.Equal(t, &CommentReplied{Comment: CommentRef{ID: c.ID}, ReplyID: r.ID}, e.Data)
}

func Test_NewCommentDetached(t *testing.T) {
	t.Parallel()

	c := testComment()
	le := comment.LostEdit{
		EditID:  null.ValueFrom(xid.New()),
		Editors: []document.Actor{document.UserActor("user2")},
		At:      timeutil.Now().Add(-time.Hour),
	}

	e := NewCommentDetached(c, le)

	assert.Equal(t, TypeCommentDetached, e.Type)
	assert.Equal(t, document.SystemActor(), e.Actor)
	assert.Equal(t, le.At, e.CreatedAt)
	assert.Equal(t, &CommentDetached{
		Comment: CommentRef{ID: c.ID},
		EditID:  le.EditID,
		Editors: []document.Actor{document.UserActor("user2")},
	}, e.Data)
}

func Test_newCommentEntry(t *testing.T) {
	t.Parallel()

	c := testComment()
	at := timeutil.Now().Add(-time.Hour)
	e := newCommentEntry(document.SystemActor(), TypeCommentReopened, c, &NoData{}, at)

	assert.Equal(t, Entry{
		ID:             e.ID,
		OrganizationID: "org1",
		DocumentID:     c.DocumentID,
		Branch:         null.ValueFrom(BranchRef{ID: c.BranchID}),
		Actor:          document.SystemActor(),
		Type:           TypeCommentReopened,
		Data:           &NoData{},
		CreatedAt:      at,
		UpdatedAt:      at,
	}, e)
}

func Test_NewTagEntry(t *testing.T) {
	t.Parallel()

	doc := testDoc()
	tg := tag.Tag{ID: xid.New(), TagName: "Production", Color: "red"}
	e := NewTagEntry(document.UserActor("user1"), TypeTagAssigned, doc, tg)

	assert.Equal(t, TypeTagAssigned, e.Type)
	assert.Equal(t, null.ValueFrom(BranchRef{ID: doc.BranchID}), e.Branch)
	assert.Equal(t, &TagChange{Tag: TagRef{ID: tg.ID, Name: "Production", Color: "red"}}, e.Data)
}

// testHook returns a hook with settings.
func testHook() hook.Hook {
	return hook.Hook{
		ID:             xid.New(),
		Type:           hook.TypeURLWatcher,
		DocumentID:     null.ValueFrom(xid.New()),
		OrganizationID: null.StringFrom("org1"),
		BranchID:       null.ValueFrom(xid.New()),
		Settings:       processor.Settings(`{"url":"a"}`),
	}
}

func Test_NewHookCreated(t *testing.T) {
	t.Parallel()

	actor := document.UserActor("user1")
	h := testHook()
	h.Status = processor.StatusActive

	ee := NewHookCreated(actor, h, nil)
	require.Len(t, ee, 1)
	assert.Equal(t, TypeHookCreated, ee[0].Type)
	assert.Equal(t, actor, ee[0].Actor)
	assert.Equal(t, &HookChange{Hook: newHookRef(h)}, ee[0].Data)

	// a reminder with a past date triggers right away.
	h.Triggered = true

	ee = NewHookCreated(actor, h, "found")
	require.Len(t, ee, 2)
	assert.Equal(t, TypeHookCreated, ee[0].Type)
	assert.Equal(t, TypeHookTriggered, ee[1].Type)
	assert.Equal(t, document.SystemActor(), ee[1].Actor)
	assert.Equal(t, &HookTriggered{Hook: newHookRef(h), Summary: "found"}, ee[1].Data)
}

func Test_NewHookUpdated(t *testing.T) {
	t.Parallel()

	user := document.UserActor("user1")

	before := testHook()
	before.Status = processor.StatusActive

	changed := before
	changed.Settings = processor.Settings(`{"url":"b"}`)

	triggered := before
	triggered.Triggered = true

	changedTriggered := changed
	changedTriggered.Triggered = true

	type entry struct {
		Type  Type
		Actor document.Actor
		Data  any
	}

	reset := entry{Type: TypeHookReset, Actor: user, Data: &HookChange{Hook: newHookRef(before)}}
	updated := entry{Type: TypeHookUpdated, Actor: user, Data: &HookUpdated{
		Hook:             newHookRef(changed),
		PreviousSettings: before.Settings,
	}}

	cc := map[string]struct {
		Actor  document.Actor
		After  hook.Hook
		Result []entry
	}{
		"Run that changes nothing": {
			Actor: document.SystemActor(),
			After: before,
		},
		"Run that triggers": {
			Actor: document.SystemActor(),
			After: triggered,
			Result: []entry{
				{Type: TypeHookTriggered, Actor: document.SystemActor(), Data: &HookTriggered{Hook: newHookRef(triggered), Summary: "found"}},
			},
		},
		"Same settings only reset the hook": {
			Actor:  user,
			After:  before,
			Result: []entry{reset},
		},
		"Other settings": {
			Actor:  user,
			After:  changed,
			Result: []entry{updated},
		},
		"Other settings that trigger": {
			Actor: user,
			After: changedTriggered,
			Result: []entry{
				updated,
				{Type: TypeHookTriggered, Actor: document.SystemActor(), Data: &HookTriggered{Hook: newHookRef(changedTriggered), Summary: "found"}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ee := NewHookUpdated(c.Actor, before, c.After, "found")
			require.Len(t, ee, len(c.Result))

			for i, exp := range c.Result {
				assert.Equal(t, exp.Type, ee[i].Type)
				assert.Equal(t, exp.Actor, ee[i].Actor)
				assert.Equal(t, exp.Data, ee[i].Data)
			}
		})
	}
}

func Test_NewHookDeleted(t *testing.T) {
	t.Parallel()

	h := testHook()
	e := NewHookDeleted(document.UserActor("user1"), h)

	assert.Equal(t, TypeHookDeleted, e.Type)
	assert.Equal(t, document.UserActor("user1"), e.Actor)
	assert.Equal(t, &HookChange{Hook: newHookRef(h)}, e.Data)
}

func Test_newHookChange(t *testing.T) {
	t.Parallel()

	h := testHook()
	e := newHookChange(document.UserActor("user1"), TypeHookReset, h)

	assert.Equal(t, TypeHookReset, e.Type)
	assert.Equal(t, document.UserActor("user1"), e.Actor)
	assert.Equal(t, &HookChange{Hook: newHookRef(h)}, e.Data)
}

func Test_newHookTransition(t *testing.T) {
	t.Parallel()

	h := testHook()
	h.Status = processor.StatusActive

	triggered := h
	triggered.Triggered = true

	failed := h
	failed.Status = processor.StatusUnreachableURL

	assert.Empty(t, newHookTransition(h, h, nil))

	ee := newHookTransition(h, triggered, "found")
	require.Len(t, ee, 1)
	assert.Equal(t, TypeHookTriggered, ee[0].Type)
	assert.Equal(t, document.SystemActor(), ee[0].Actor)
	assert.Equal(t, &HookTriggered{Hook: newHookRef(triggered), Summary: "found"}, ee[0].Data)

	ee = newHookTransition(h, failed, nil)
	require.Len(t, ee, 1)
	assert.Equal(t, TypeHookNeedsAttention, ee[0].Type)
	assert.Equal(t, document.SystemActor(), ee[0].Actor)
	assert.Equal(t, &HookNeedsAttention{Hook: newHookRef(failed), Status: failed.Status}, ee[0].Data)
}

func Test_newHookEntry(t *testing.T) {
	t.Parallel()

	h := testHook()
	e := newHookEntry(document.SystemActor(), TypeHookReset, h, &NoData{})

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     h.DocumentID.V,
		Branch:         null.ValueFrom(BranchRef{ID: h.BranchID.V}),
		Actor:          document.SystemActor(),
		Type:           TypeHookReset,
		Data:           &NoData{},
	}, e), e)
}

func Test_newBranchEntry(t *testing.T) {
	t.Parallel()

	doc := testDoc()
	e := newBranchEntry(document.UserActor("user1"), doc, TypeReviewApproved, &NoData{})

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		Branch:         null.ValueFrom(BranchRef{ID: doc.BranchID}),
		Actor:          document.UserActor("user1"),
		Type:           TypeReviewApproved,
		Data:           &NoData{},
	}, e), e)
}

// testRules returns rules with a user and a group grant.
func testRules(documentID xid.ID) access.Rules {
	return access.Rules{
		SourceDocumentID: documentID,
		Everyone:         access.RoleViewer,
		Grants: []access.Grant{
			{
				Subject:    access.Subject{Type: access.SubjectUser, ID: "u1"},
				Role:       access.RoleAdmin,
				Maintainer: true,
			},
			{
				Subject: access.Subject{Type: access.SubjectGroup, ID: "g1"},
				Role:    access.RoleEditor,
				Options: access.GroupOptions{MaintainerIDs: []string{"u2"}},
			},
		},
	}
}

func Test_NewRulesChanged(t *testing.T) {
	docID := xid.New()

	cc := map[string]struct {
		Before access.Rules
		After  access.Rules
		Type   Type
		OK     bool
	}{
		"Nothing changed": {
			Before: testRules(docID),
			After:  testRules(docID),
		},
		"Rules set": {
			After: testRules(docID),
			Type:  TypeAccessRulesChanged,
			OK:    true,
		},
		"Rules cleared": {
			Before: testRules(docID),
			Type:   TypeAccessRulesInherited,
			OK:     true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			names := map[string]string{"g1": "Writers"}

			e, ok := NewRulesChanged(document.UserActor("user1"), "org1", docID, c.Before, c.After, names)
			assert.Equal(t, c.OK, ok)

			if !ok {
				assert.Equal(t, Entry{}, e)

				return
			}

			assert.Equal(t, stamped(t, Entry{
				OrganizationID: "org1",
				DocumentID:     docID,
				Actor:          document.UserActor("user1"),
				Type:           c.Type,
				Data:           newAccessChange(c.Before, c.After, names),
			}, e), e)
		})
	}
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

func Test_newDocumentEntry(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	e := newDocumentEntry(document.SystemActor(), "org1", docID, TypeAccessRulesInherited, &NoData{})

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     docID,
		Actor:          document.SystemActor(),
		Type:           TypeAccessRulesInherited,
		Data:           &NoData{},
	}, e), e)
}
