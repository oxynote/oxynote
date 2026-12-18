package activity

import (
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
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
		"Comment":  {Type: TypeCommentReplyEdited, Result: CategoryComment},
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

	actor := Actor{Kind: ActorKindUser, UserID: null.StringFrom("user1")}
	doc := document.Document{
		BranchID:       xid.New(),
		ID:             xid.New(),
		OrganizationID: "org1",
	}
	at := timeutil.Now().Truncate(time.Second)
	historyEntryID := xid.New()

	e := NewContentEdited(actor, doc, historyEntryID, at)

	assert.Equal(t, actor, e.Actor)
	assert.Equal(t, NewTarget(TargetKindHistoryEntry, historyEntryID.String()), e.Target)
	assert.False(t, e.ID.IsNil())
	assert.Equal(t, "org1", e.OrganizationID)
	assert.Equal(t, doc.ID, e.DocumentID)
	assert.Equal(t, null.ValueFrom(doc.BranchID), e.BranchID)
	assert.Equal(t, TypeContentEdited, e.Type)
	assert.Equal(t, CategoryContent, e.Category)
	assert.Equal(t, Metadata{MetaKeyFromHistoryEntryID: historyEntryID.String()}, e.Metadata)
	assert.Equal(t, at, e.CreatedAt)
	assert.Equal(t, at, e.UpdatedAt)
}

// stamped returns the wanted entry with the id and times the constructor
// made, so the rest of the entry can be compared whole.
func stamped(t *testing.T, want, got Entry) Entry {
	t.Helper()

	assert.False(t, got.ID.IsNil())
	assert.WithinDuration(t, timeutil.Now(), got.CreatedAt, time.Minute)
	assert.Equal(t, got.CreatedAt, got.UpdatedAt)

	want.ID = got.ID
	want.CreatedAt = got.CreatedAt
	want.UpdatedAt = got.UpdatedAt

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

	actor := UserActor("user1")
	doc := testDoc()

	e := NewDocumentCreated(actor, doc)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		BranchID:       null.ValueFrom(doc.BranchID),
		Actor:          actor,
		Type:           TypeDocumentCreated,
		Category:       CategoryDocument,
		Metadata:       Metadata{},
	}, e), e)
}

func Test_NewDocumentDuplicated(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	doc := testDoc()
	sourceID := xid.New()

	e := NewDocumentDuplicated(actor, doc, sourceID)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		BranchID:       null.ValueFrom(doc.BranchID),
		Actor:          actor,
		Type:           TypeDocumentDuplicated,
		Category:       CategoryDocument,
		Target:         NewTarget(TargetKindDocument, sourceID.String()),
		Metadata:       Metadata{},
	}, e), e)
}

func Test_newDocumentRenamed(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	before := testDoc()
	before.DocumentName = "Old"
	after := before
	after.DocumentName = "New"

	e := newDocumentRenamed(actor, before, after)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     after.ID,
		BranchID:       null.ValueFrom(after.BranchID),
		Actor:          actor,
		Type:           TypeDocumentRenamed,
		Category:       CategoryDocument,
		Metadata:       Metadata{MetaKeyFrom: "Old", MetaKeyTo: "New"},
	}, e), e)
}

func Test_newDocumentIconChanged(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	before := testDoc()
	before.Icon = "lucide:file"
	after := before
	after.Icon = "lucide:book"

	e := newDocumentIconChanged(actor, before, after)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     after.ID,
		BranchID:       null.ValueFrom(after.BranchID),
		Actor:          actor,
		Type:           TypeDocumentIconChanged,
		Category:       CategoryDocument,
		Metadata:       Metadata{MetaKeyFrom: "lucide:file", MetaKeyTo: "lucide:book"},
	}, e), e)
}

func Test_NewDocumentMoved(t *testing.T) {
	docID, parentID := xid.New(), xid.New()

	cc := map[string]struct {
		From     null.Value[xid.ID]
		To       null.Value[xid.ID]
		Metadata Metadata
	}{
		"Moved under a parent": {
			To:       null.ValueFrom(parentID),
			Metadata: Metadata{MetaKeyFrom: null.Value[xid.ID]{}, MetaKeyTo: null.ValueFrom(parentID)},
		},
		"Moved to the top level": {
			From:     null.ValueFrom(parentID),
			Metadata: Metadata{MetaKeyFrom: null.ValueFrom(parentID), MetaKeyTo: null.Value[xid.ID]{}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			e := NewDocumentMoved(UserActor("user1"), "org1", docID, c.From, c.To)

			assert.Equal(t, stamped(t, Entry{
				OrganizationID: "org1",
				DocumentID:     docID,
				Actor:          UserActor("user1"),
				Type:           TypeDocumentMoved,
				Category:       CategoryDocument,
				Metadata:       c.Metadata,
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

	user1 := document.Editor{UserID: "user1", Kind: "user"}
	mcp2 := document.Editor{UserID: "user2", Kind: "mcp", ClientID: null.StringFrom("client1")}
	editors := []document.Editor{user1, mcp2}

	cc := map[string]struct {
		After   document.Document
		Input   document.UpdateInput
		Editors []Actor
		Types   []Type
		Actors  []Actor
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
			Editors: []Actor{UserActor("user1"), MCPActor("user2", "client1")},
		},
		"Rename with no editors": {
			After:  renamed,
			Input:  document.UpdateInput{Renamer: null.ValueFrom(user1)},
			Types:  []Type{TypeDocumentRenamed},
			Actors: []Actor{UserActor("user1")},
		},
		"Rename by one while another edits": {
			After:   both,
			Input:   document.UpdateInput{Editors: []document.Editor{mcp2}, Renamer: null.ValueFrom(user1)},
			Editors: []Actor{MCPActor("user2", "client1")},
			Types:   []Type{TypeDocumentRenamed},
			Actors:  []Actor{UserActor("user1")},
		},
		"Rename with no renamer": {
			After: renamed,
			Input: document.UpdateInput{Editors: editors},
		},
		"Icon change": {
			After:  iconChanged,
			Input:  document.UpdateInput{IconChanger: null.ValueFrom(mcp2)},
			Types:  []Type{TypeDocumentIconChanged},
			Actors: []Actor{MCPActor("user2", "client1")},
		},
		"Rename by one and icon change by another": {
			After:  retitled,
			Input:  document.UpdateInput{Renamer: null.ValueFrom(user1), IconChanger: null.ValueFrom(mcp2)},
			Types:  []Type{TypeDocumentRenamed, TypeDocumentIconChanged},
			Actors: []Actor{UserActor("user1"), MCPActor("user2", "client1")},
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
			}
		})
	}
}

func Test_newEditorActor(t *testing.T) {
	cc := map[string]struct {
		Editor document.Editor
		Result Actor
	}{
		"User": {
			Editor: document.Editor{UserID: "user1", Kind: "user"},
			Result: UserActor("user1"),
		},
		"Assistant": {
			Editor: document.Editor{UserID: "user1", Kind: "assistant"},
			Result: AssistantActor("user1"),
		},
		"MCP client": {
			Editor: document.Editor{UserID: "user1", Kind: "mcp", ClientID: null.StringFrom("client1")},
			Result: MCPActor("user1", "client1"),
		},
		"Unknown kind": {
			Editor: document.Editor{UserID: "user1", Kind: "robot"},
			Result: UserActor("user1"),
		},
		"System kind": {
			Editor: document.Editor{UserID: "user1", Kind: "system"},
			Result: UserActor("user1"),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, newEditorActor(c.Editor))
		})
	}
}

func Test_NewBranchForked(t *testing.T) {
	t.Parallel()

	source := testDoc()
	fork := source
	fork.BranchID = xid.New()

	entries := NewBranchForked(UserActor("user1"), source, fork)

	require.Len(t, entries, 2)
	assert.Equal(t, TypeBranchForked, entries[0].Type)
	assert.Equal(t, null.ValueFrom(source.BranchID), entries[0].BranchID)
	assert.Equal(t, NewTarget(TargetKindBranch, fork.BranchID.String()), entries[0].Target)
	assert.Equal(t, TypeBranchForked, entries[1].Type)
	assert.Equal(t, null.ValueFrom(fork.BranchID), entries[1].BranchID)
	assert.Equal(t, NewTarget(TargetKindBranch, source.BranchID.String()), entries[1].Target)
}

func Test_NewBranchMerged(t *testing.T) {
	t.Parallel()

	source := testDoc()
	target := source
	target.BranchID = xid.New()

	historyEntryID := xid.New()

	entries := NewBranchMerged(UserActor("user1"), source, target, historyEntryID)

	branches := Metadata{
		MetaKeyFromBranchID: source.BranchID.String(),
		MetaKeyToBranchID:   target.BranchID.String(),
	}

	require.Len(t, entries, 2)
	assert.Equal(t, TypeBranchMerged, entries[0].Type)
	assert.Equal(t, null.ValueFrom(source.BranchID), entries[0].BranchID)
	assert.Equal(t, NewTarget(TargetKindBranch, target.BranchID.String()), entries[0].Target)
	assert.Equal(t, branches, entries[0].Metadata)
	assert.Equal(t, TypeBranchMerged, entries[1].Type)
	assert.Equal(t, null.ValueFrom(target.BranchID), entries[1].BranchID)
	assert.Equal(t, NewTarget(TargetKindHistoryEntry, historyEntryID.String()), entries[1].Target)
	assert.Equal(t, Metadata{
		MetaKeyFromBranchID:       source.BranchID.String(),
		MetaKeyToBranchID:         target.BranchID.String(),
		MetaKeyFromHistoryEntryID: historyEntryID.String(),
	}, entries[1].Metadata)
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

			entries := NewBranchUpdated(UserActor("user1"), c.Before, c.After)

			types := make([]Type, 0, len(entries))
			for _, e := range entries {
				types = append(types, e.Type)

				if e.Type == TypeBranchRenamed {
					assert.Equal(t, Metadata{MetaKeyFrom: c.Before.BranchName, MetaKeyTo: c.After.BranchName}, e.Metadata)
				}
			}

			assert.Equal(t, c.Types, types)
		})
	}
}

func Test_NewReviewRequested(t *testing.T) {
	cc := map[string]struct {
		ApprovalReset bool
		Metadata      Metadata
	}{
		"New request":                   {Metadata: Metadata{}},
		"Request that cleared approval": {ApprovalReset: true, Metadata: Metadata{MetaKeyApprovalReset: true}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			actor := UserActor("user1")
			doc := testDoc()

			e := NewReviewRequested(actor, doc, "user2", c.ApprovalReset)

			assert.Equal(t, stamped(t, Entry{
				OrganizationID: "org1",
				DocumentID:     doc.ID,
				BranchID:       null.ValueFrom(doc.BranchID),
				Actor:          actor,
				Type:           TypeReviewRequested,
				Category:       CategoryReview,
				Target:         NewTarget(TargetKindUser, "user2"),
				Metadata:       c.Metadata,
			}, e), e)
		})
	}
}

func Test_NewReviewWithdrawn(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	doc := testDoc()

	e := NewReviewWithdrawn(actor, doc, "user2")

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		BranchID:       null.ValueFrom(doc.BranchID),
		Actor:          actor,
		Type:           TypeReviewWithdrawn,
		Category:       CategoryReview,
		Target:         NewTarget(TargetKindUser, "user2"),
		Metadata:       Metadata{},
	}, e), e)
}

func Test_NewReviewEntry(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	doc := testDoc()

	e := NewReviewEntry(actor, TypeReviewApproved, doc)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		BranchID:       null.ValueFrom(doc.BranchID),
		Actor:          actor,
		Type:           TypeReviewApproved,
		Category:       CategoryReview,
		Metadata:       Metadata{},
	}, e), e)
}

func Test_NewCommentEntry(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	c := comment.Comment{
		ID:             xid.New(),
		DocumentID:     xid.New(),
		OrganizationID: "org1",
		BranchID:       xid.New(),
	}
	rev := comment.NewRevision(c)

	e := NewCommentEntry(actor, TypeCommentResolved, c, rev)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     c.DocumentID,
		BranchID:       null.ValueFrom(c.BranchID),
		Actor:          actor,
		Type:           TypeCommentResolved,
		Category:       CategoryComment,
		Target:         NewTarget(TargetKindCommentRevision, rev.ID.String()),
		Metadata:       Metadata{MetaKeyCommentID: c.ID.String()},
	}, e), e)
}

func Test_NewReplyEntry(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	c := comment.Comment{
		ID:             xid.New(),
		DocumentID:     xid.New(),
		OrganizationID: "org1",
		BranchID:       xid.New(),
	}
	rev := comment.NewReplyRevision(comment.Reply{ID: xid.New(), CommentID: c.ID})

	e := NewReplyEntry(actor, TypeCommentReplied, c, rev)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     c.DocumentID,
		BranchID:       null.ValueFrom(c.BranchID),
		Actor:          actor,
		Type:           TypeCommentReplied,
		Category:       CategoryComment,
		Target:         NewTarget(TargetKindReplyRevision, rev.ID.String()),
		Metadata: Metadata{
			MetaKeyCommentID: c.ID.String(),
			MetaKeyReplyID:   rev.ReplyID.String(),
		},
	}, e), e)
}

func Test_NewTagEntry(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	doc := testDoc()
	tg := tag.Tag{ID: xid.New(), TagName: "Production"}

	e := NewTagEntry(actor, TypeTagAssigned, doc, tg)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		BranchID:       null.ValueFrom(doc.BranchID),
		Actor:          actor,
		Type:           TypeTagAssigned,
		Category:       CategoryTag,
		Target:         NewTarget(TargetKindTag, tg.ID.String()),
		Metadata:       Metadata{MetaKeyTagName: "Production"},
	}, e), e)
}

func Test_NewHookEntry(t *testing.T) {
	t.Parallel()

	h := hook.Hook{
		ID:             xid.New(),
		Type:           hook.TypeURLWatcher,
		DocumentID:     null.ValueFrom(xid.New()),
		OrganizationID: null.StringFrom("org1"),
		BranchID:       null.ValueFrom(xid.New()),
	}

	e := NewHookEntry(SystemActor(), TypeHookTriggered, h)

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     h.DocumentID.V,
		BranchID:       h.BranchID,
		Actor:          SystemActor(),
		Type:           TypeHookTriggered,
		Category:       CategoryHook,
		Target:         NewTarget(TargetKindHook, h.ID.String()),
		Metadata:       Metadata{MetaKeyHookType: hook.TypeURLWatcher},
	}, e), e)
}

func Test_newBranchEntry(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	doc := testDoc()
	target := NewTarget(TargetKindUser, "user2")

	e := newBranchEntry(actor, doc, TypeReviewRequested, target, Metadata{"key": "value"})

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     doc.ID,
		BranchID:       null.ValueFrom(doc.BranchID),
		Actor:          actor,
		Type:           TypeReviewRequested,
		Category:       CategoryReview,
		Target:         target,
		Metadata:       Metadata{"key": "value"},
	}, e), e)
}

func Test_newBranchPair(t *testing.T) {
	t.Parallel()

	actor := UserActor("user1")
	from := testDoc()
	to := from
	to.BranchID = xid.New()

	md := Metadata{
		MetaKeyFromBranchID: from.BranchID.String(),
		MetaKeyToBranchID:   to.BranchID.String(),
	}

	entries := newBranchPair(actor, TypeBranchMerged, from, to)

	require.Len(t, entries, 2)
	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     from.ID,
		BranchID:       null.ValueFrom(from.BranchID),
		Actor:          actor,
		Type:           TypeBranchMerged,
		Category:       CategoryBranch,
		Target:         NewTarget(TargetKindBranch, to.BranchID.String()),
		Metadata:       md,
	}, entries[0]), entries[0])
	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     to.ID,
		BranchID:       null.ValueFrom(to.BranchID),
		Actor:          actor,
		Type:           TypeBranchMerged,
		Category:       CategoryBranch,
		Target:         NewTarget(TargetKindBranch, from.BranchID.String()),
		Metadata:       md,
	}, entries[1]), entries[1])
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
	actor := UserActor("user1")
	docID := xid.New()
	names := map[string]string{"g1": "Writers", "g2": "Readers"}
	members := access.Rules{
		SourceDocumentID: docID,
		Everyone:         access.RoleViewer,
		Grants:           testRules(docID).Grants[:1],
	}

	cc := map[string]struct {
		Before access.Rules
		After  access.Rules
		Result Entry
		OK     bool
	}{
		"Nothing changed": {
			Before: testRules(docID),
			After:  testRules(docID),
		},
		"Successful change": {
			Before: access.Rules{},
			After:  testRules(docID),
			Result: Entry{
				OrganizationID: "org1",
				DocumentID:     docID,
				Actor:          actor,
				Type:           TypeAccessRulesChanged,
				Category:       CategoryAccess,
				Metadata: Metadata{
					MetaKeyEveryone: Metadata{
						MetaKeyFrom: access.Role(""),
						MetaKeyTo:   access.RoleViewer,
					},
					MetaKeyAdded:      testRules(docID).Grants,
					MetaKeyGroupNames: map[string]string{"g1": "Writers"},
				},
			},
			OK: true,
		},
		"Successful change without groups": {
			Before: access.Rules{},
			After:  members,
			Result: Entry{
				OrganizationID: "org1",
				DocumentID:     docID,
				Actor:          actor,
				Type:           TypeAccessRulesChanged,
				Category:       CategoryAccess,
				Metadata:       rulesDiff(access.Rules{}, members),
			},
			OK: true,
		},
		"Rules cleared": {
			Before: testRules(docID),
			After:  access.Rules{},
			Result: Entry{
				OrganizationID: "org1",
				DocumentID:     docID,
				Actor:          actor,
				Type:           TypeAccessRulesInherited,
				Category:       CategoryAccess,
				Metadata: Metadata{
					MetaKeyEveryone: Metadata{
						MetaKeyFrom: access.RoleViewer,
						MetaKeyTo:   access.Role(""),
					},
					MetaKeyRemoved:    testRules(docID).Grants,
					MetaKeyGroupNames: map[string]string{"g1": "Writers"},
				},
			},
			OK: true,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			e, ok := NewRulesChanged(actor, "org1", docID, c.Before, c.After, names)
			assert.Equal(t, c.OK, ok)

			if !ok {
				assert.Equal(t, Entry{}, e)

				return
			}

			assert.Equal(t, stamped(t, c.Result, e), e)
		})
	}
}

func Test_newDocumentEntry(t *testing.T) {
	t.Parallel()

	docID := xid.New()

	e := newDocumentEntry(SystemActor(), "org1", docID, TypeAccessRulesInherited, Metadata{"key": "value"})

	assert.Equal(t, stamped(t, Entry{
		OrganizationID: "org1",
		DocumentID:     docID,
		Actor:          SystemActor(),
		Type:           TypeAccessRulesInherited,
		Category:       CategoryAccess,
		Metadata:       Metadata{"key": "value"},
	}, e), e)
}

func Test_rulesDiff(t *testing.T) {
	docID := xid.New()
	maintained := func(ids ...string) access.Rules {
		r := testRules(docID)
		r.Grants[1].Options = access.GroupOptions{MaintainerIDs: ids}

		return r
	}

	demoted, promoted := testRules(docID).Grants[0], testRules(docID).Grants[1]
	demoted.Maintainer = false
	promoted.Role = access.RoleAdmin

	cc := map[string]struct {
		Before access.Rules
		After  access.Rules
		Result Metadata
	}{
		"Nothing changed": {
			Before: testRules(docID),
			After:  testRules(docID),
			Result: Metadata{},
		},
		"Grants in another order": {
			Before: testRules(docID),
			After: access.Rules{
				SourceDocumentID: docID,
				Everyone:         access.RoleViewer,
				Grants:           []access.Grant{testRules(docID).Grants[1], testRules(docID).Grants[0]},
			},
			Result: Metadata{},
		},
		"Everyone changed": {
			Before: testRules(docID),
			After: access.Rules{
				SourceDocumentID: docID,
				Everyone:         access.RoleHidden,
				Grants:           testRules(docID).Grants,
			},
			Result: Metadata{
				MetaKeyEveryone: Metadata{
					MetaKeyFrom: access.RoleViewer,
					MetaKeyTo:   access.RoleHidden,
				},
			},
		},
		"Grants added and removed": {
			Before: access.Rules{
				SourceDocumentID: docID,
				Everyone:         access.RoleViewer,
				Grants:           testRules(docID).Grants[:1],
			},
			After: access.Rules{
				SourceDocumentID: docID,
				Everyone:         access.RoleViewer,
				Grants:           testRules(docID).Grants[1:],
			},
			Result: Metadata{
				MetaKeyAdded:   testRules(docID).Grants[1:],
				MetaKeyRemoved: testRules(docID).Grants[:1],
			},
		},
		"Role and maintainer changed": {
			Before: testRules(docID),
			After: access.Rules{
				SourceDocumentID: docID,
				Everyone:         access.RoleViewer,
				Grants:           []access.Grant{demoted, promoted},
			},
			Result: Metadata{
				MetaKeyChanged: []Metadata{
					{MetaKeyFrom: testRules(docID).Grants[0], MetaKeyTo: demoted},
					{MetaKeyFrom: testRules(docID).Grants[1], MetaKeyTo: promoted},
				},
			},
		},
		"Listed maintainers changed": {
			Before: maintained("u2"),
			After:  maintained("u2", "u3"),
			Result: Metadata{
				MetaKeyChanged: []Metadata{{
					MetaKeyFrom: maintained("u2").Grants[1],
					MetaKeyTo:   maintained("u2", "u3").Grants[1],
				}},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, rulesDiff(c.Before, c.After))
		})
	}
}
