package manager

import (
	"context"
	"log/slog"
	"testing"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/file"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// _actor is who every test writes as.
var _actor = activity.AssistantActor("u1")

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.IgnoreBleveWorkers())
}

func Test_NewManager(t *testing.T) {
	t.Parallel()

	db, hooks, queue := &DBMock{}, &HookManagerMock{}, &SearchQueueMock{}
	storer, checker := &StorerMock{}, &ContentCheckerMock{}

	opts := Options{AppURL: "https://app.test", PublicURL: "https://api.test"}

	m := NewManager(slog.New(slog.DiscardHandler), db, hooks, queue, storer, checker, opts)
	require.NotNil(t, m)
	assert.NotNil(t, m.log)
	assert.Same(t, db, m.db)
	assert.Same(t, hooks, m.hooks)
	assert.Same(t, queue, m.searchQueue)
	assert.Same(t, storer, m.storer)
	assert.Same(t, checker, m.checker)
	assert.Equal(t, opts, m.opts)

	// a manager nobody listens to still writes.
	assert.NotPanics(t, func() {
		m.treeCallback("org1")
		m.tagTreeCallback("org1")
		m.accessCallback(t.Context(), "org1", xid.New())
	})
}

func Test_Manager_BindTreeChange(t *testing.T) {
	t.Parallel()

	m, _ := newTestManager(&DBMock{})

	var got string

	m.BindTreeChange(func(organizationID string) { got = organizationID })
	m.treeCallback("org1")

	assert.Equal(t, "org1", got)
}

func Test_Manager_BindTagTreeChange(t *testing.T) {
	t.Parallel()

	m, _ := newTestManager(&DBMock{})

	var got string

	m.BindTagTreeChange(func(organizationID string) { got = organizationID })
	m.tagTreeCallback("org1")

	assert.Equal(t, "org1", got)
}

func Test_Manager_BindAccessChange(t *testing.T) {
	t.Parallel()

	m, _ := newTestManager(&DBMock{})
	id := xid.New()

	var got string

	m.BindAccessChange(func(_ context.Context, organizationID string, documentID xid.ID) {
		got = organizationID + " " + documentID.String()
	})
	m.accessCallback(t.Context(), "org1", id)

	assert.Equal(t, "org1 "+id.String(), got)
}

func Test_Manager_CreateDocument(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tx       *TxMock
		BeginErr error
		Role     access.Role
		Inserts  int
		Moves    int
		Commits  int
		Changes  []string
		Err      error
	}{
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Parent the member cannot edit": {
			Tx:   &TxMock{},
			Role: access.RoleViewer,
			Err:  access.ErrInsufficientRole,
		},
		"Error returned by Tx.InsertDocument": {
			Tx:      &TxMock{InsertDocumentFunc: func(context.Context, document.Document) error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.MoveDocumentToTop": {
			Tx:      &TxMock{MoveDocumentToTopFunc: func(context.Context, xid.ID, null.Value[xid.ID], string) error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 1,
			Moves:   1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.Commit": {
			Tx:      &TxMock{CommitFunc: func() error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 1,
			Moves:   1,
			Commits: 1,
			Err:     assert.AnError,
		},
		"Successful create": {
			Tx:      &TxMock{},
			Role:    access.RoleEditor,
			Inserts: 1,
			Moves:   1,
			Commits: 1,
			Changes: []string{"tree org1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			doc := testDocument(null.ValueFrom(xid.New()))

			stubAccess(c.Tx, c.Role)

			m, changes := newTestManager(&DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)})

			err := m.CreateDocument(t.Context(), _actor, doc)
			testutil.AssertEqualError(t, c.Err, err)

			assertParentChecked(t, c.Tx, doc.ParentID.V, c.BeginErr == nil)
			require.Len(t, c.Tx.InsertDocumentCalls(), c.Inserts)
			require.Len(t, c.Tx.MoveDocumentToTopCalls(), c.Moves)
			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Equal(t, c.Changes, *changes)

			if c.Inserts != 0 {
				assert.Equal(t, doc, c.Tx.InsertDocumentCalls()[0].Doc)
			}

			if c.Moves != 0 {
				move := c.Tx.MoveDocumentToTopCalls()[0]
				assert.Equal(t, doc.ID, move.ID)
				assert.Equal(t, doc.ParentID, move.ParentID)
				assert.Equal(t, "org1", move.OrganizationID)
			}
		})
	}
}

func Test_Manager_DuplicateDocument(t *testing.T) {
	t.Parallel()

	const fileID = "img-1-aaaaaaaaaaaaaaa"

	source := testDocument(null.ValueFrom(xid.New()))
	source.Content = document.RootBlock{
		Type: document.BlockNodeDoc,
		Content: []document.Block{{
			Type: document.BlockNodeImageBlock,
			Attrs: document.Attributes{
				"uid": fileID,
				"src": "https://app.test/core" + document.FilePath(source.ID, fileID, "shot.png"),
			},
		}},
	}

	cc := map[string]struct {
		Tx       *TxMock
		FetchErr error
		BeginErr error
		Role     access.Role
		Inserts  int
		Moves    int
		Commits  int
		Changes  []string
		Err      error
	}{
		"Error returned by DB.FetchDocument": {
			Tx:       &TxMock{},
			FetchErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Parent the member cannot edit": {
			Tx:   &TxMock{},
			Role: access.RoleViewer,
			Err:  access.ErrInsufficientRole,
		},
		"Error returned by Tx.InsertDocument": {
			Tx:      &TxMock{InsertDocumentFunc: func(context.Context, document.Document) error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.MoveDocumentToTop": {
			Tx:      &TxMock{MoveDocumentToTopFunc: func(context.Context, xid.ID, null.Value[xid.ID], string) error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 1,
			Moves:   1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.Commit": {
			Tx:      &TxMock{CommitFunc: func() error { return assert.AnError }},
			Role:    access.RoleEditor,
			Inserts: 1,
			Moves:   1,
			Commits: 1,
			Err:     assert.AnError,
		},
		"Successful duplicate": {
			Tx:      &TxMock{},
			Role:    access.RoleEditor,
			Inserts: 1,
			Moves:   1,
			Commits: 1,
			// the copy carries the source's tags, so both trees change.
			Changes: []string{"tree org1", "tags org1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubAccess(c.Tx, c.Role)
			c.Tx.FetchDocumentHooksByBranchIDFunc = func(context.Context, xid.ID, string) ([]hook.Hook, error) {
				return []hook.Hook{{BlockID: null.StringFrom(fileID)}}, nil
			}

			// the caller leaves as soon as the copy is stored.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if c.Tx.CommitFunc == nil {
				c.Tx.CommitFunc = func() error {
					cancel()

					return nil
				}
			}

			db := &DBMock{
				BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr),
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*document.Document, error) {
					return &source, c.FetchErr
				},
				FetchDocumentFileFunc: func(_ context.Context, id, organizationID string) (*file.File, error) {
					f := file.NewFile(id, file.LocationDocument, "key", source.ID, organizationID, "shot.png", 1024, "image/png")

					return &f, nil
				},
			}

			m, changes := newTestManager(db)
			m.storer = &StorerMock{CopyFunc: func(ctx context.Context, _, _, _, _ string) error {
				assert.NoError(t, ctx.Err())

				return nil
			}}

			doc, err := m.DuplicateDocument(ctx, _actor, source.ID, "org1")
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, db.FetchDocumentCalls(), 1)
			assert.Equal(t, source.ID, db.FetchDocumentCalls()[0].ID)
			assert.Equal(t, document.DefaultBranch, db.FetchDocumentCalls()[0].BranchName)

			assertParentChecked(t, c.Tx, source.ParentID.V, c.FetchErr == nil && c.BeginErr == nil)
			require.Len(t, c.Tx.InsertDocumentCalls(), c.Inserts)
			require.Len(t, c.Tx.MoveDocumentToTopCalls(), c.Moves)
			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Equal(t, c.Changes, *changes)

			hooks := m.hooks.(*HookManagerMock).SetUpBranchCalls()
			copies := m.storer.(*StorerMock).CopyCalls()

			if err != nil {
				assert.Equal(t, document.Document{}, doc)
				assert.Empty(t, hooks)
				assert.Empty(t, copies)

				return
			}

			assert.Equal(t, c.Tx.InsertDocumentCalls()[0].Doc, doc)
			assert.NotEqual(t, source.ID, doc.ID)
			assert.Equal(t, null.StringFrom("u1"), doc.CreatedBy)

			move := c.Tx.MoveDocumentToTopCalls()[0]
			assert.Equal(t, doc.ID, move.ID)
			assert.Equal(t, doc.ParentID, move.ParentID)
			assert.Equal(t, "org1", move.OrganizationID)

			require.Len(t, hooks, 1)
			assert.Equal(t, doc.BranchID, hooks[0].BranchID)
			assert.Equal(t, "org1", hooks[0].OrganizationID)
			require.Len(t, copies, 1)

			// the copied block has a new id, which its hook and its file
			// follow.
			image := doc.Content.Content[0]

			require.Len(t, c.Tx.InsertDocumentHookCalls(), 1)
			assert.Equal(t, image.Attrs["uid"], c.Tx.InsertDocumentHookCalls()[0].Hk.BlockID.String)
			assert.Contains(t, image.Attrs["src"], copies[0].DstID)
		})
	}
}

func Test_Manager_insertDuplicate(t *testing.T) {
	t.Parallel()

	source, doc := testDocument(null.Value[xid.ID]{}), testDocument(null.Value[xid.ID]{})

	cc := map[string]struct {
		Tx       *TxMock
		Hooks    int
		Records  int
		TagsCopy int
		Rules    int
		Err      error
	}{
		"Error returned by Tx.InsertDocument": {
			Tx:  &TxMock{InsertDocumentFunc: func(context.Context, document.Document) error { return assert.AnError }},
			Err: assert.AnError,
		},
		"Error returned by Tx.InsertDocumentHook": {
			Tx:    &TxMock{InsertDocumentHookFunc: func(context.Context, hook.Hook) error { return assert.AnError }},
			Hooks: 1,
			Err:   assert.AnError,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			Tx:      &TxMock{InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error { return assert.AnError }},
			Hooks:   1,
			Records: 1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.CopyBranchTags": {
			Tx:       &TxMock{CopyBranchTagsFunc: func(context.Context, string, xid.ID, xid.ID) error { return assert.AnError }},
			Hooks:    1,
			Records:  1,
			TagsCopy: 1,
			Err:      assert.AnError,
		},
		"Error returned by Tx.CopyDocumentRules": {
			Tx:       &TxMock{CopyDocumentRulesFunc: func(context.Context, xid.ID, xid.ID, string) error { return assert.AnError }},
			Hooks:    1,
			Records:  1,
			TagsCopy: 1,
			Rules:    1,
			Err:      assert.AnError,
		},
		"Successful insert": {
			Tx:       &TxMock{},
			Hooks:    1,
			Records:  1,
			TagsCopy: 1,
			Rules:    1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.Tx.FetchDocumentHooksByBranchIDFunc = func(_ context.Context, branchID xid.ID, _ string) ([]hook.Hook, error) {
				assert.Equal(t, source.BranchID, branchID)

				return []hook.Hook{{BlockID: null.StringFrom("old")}}, nil
			}

			m, _ := newTestManager(&DBMock{})

			err := m.insertDuplicate(t.Context(), c.Tx, _actor, source, doc, map[string]string{"old": "new"})
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, c.Tx.InsertDocumentCalls(), 1)
			assert.Equal(t, doc, c.Tx.InsertDocumentCalls()[0].Doc)

			// a duplicate copies rules, so it never starts with its
			// creator's.
			assert.Empty(t, c.Tx.ReplaceDocumentRulesCalls())

			require.Len(t, c.Tx.InsertDocumentHookCalls(), c.Hooks)

			for _, call := range c.Tx.InsertDocumentHookCalls() {
				assert.Equal(t, null.ValueFrom(doc.ID), call.Hk.DocumentID)
				assert.Equal(t, null.ValueFrom(doc.BranchID), call.Hk.BranchID)
				assert.Equal(t, null.StringFrom("new"), call.Hk.BlockID)
			}

			require.Len(t, c.Tx.InsertDocumentActivityEntriesCalls(), c.Records)

			for _, call := range c.Tx.InsertDocumentActivityEntriesCalls() {
				require.Len(t, call.Entries, 1)
				assert.Equal(t, activity.TypeDocumentDuplicated, call.Entries[0].Type)
				assert.Equal(t, activity.NewTarget(activity.TargetKindDocument, source.ID.String()), call.Entries[0].Target)
			}

			require.Len(t, c.Tx.CopyBranchTagsCalls(), c.TagsCopy)

			for _, call := range c.Tx.CopyBranchTagsCalls() {
				assert.Equal(t, "org1", call.OrganizationID)
				assert.Equal(t, source.BranchID, call.FromBranchID)
				assert.Equal(t, doc.BranchID, call.ToBranchID)
			}

			require.Len(t, c.Tx.CopyDocumentRulesCalls(), c.Rules)

			for _, call := range c.Tx.CopyDocumentRulesCalls() {
				assert.Equal(t, source.ID, call.FromID)
				assert.Equal(t, doc.ID, call.DocumentID)
				assert.Equal(t, "org1", call.OrganizationID)
			}
		})
	}
}

func Test_Manager_copyFiles(t *testing.T) {
	t.Parallel()

	sourceID := xid.New()
	doc := testDocument(null.Value[xid.ID]{})

	cc := map[string]struct {
		Files     map[string]string
		OwnerID   xid.ID
		FetchErr  error
		InsertErr error
		CopyErr   error
		Fetches   int
		Inserts   int
		Copies    int
	}{
		"Nothing to copy": {},
		"Error returned by DB.FetchDocumentFile": {
			Files:    map[string]string{"old-1": "new-1"},
			OwnerID:  sourceID,
			FetchErr: assert.AnError,
			Fetches:  1,
		},
		"File of another document": {
			Files:   map[string]string{"old-1": "new-1"},
			OwnerID: xid.New(),
			Fetches: 1,
		},
		"Error returned by DB.InsertDocumentFile": {
			Files:     map[string]string{"old-1": "new-1"},
			OwnerID:   sourceID,
			InsertErr: assert.AnError,
			Fetches:   1,
			Inserts:   1,
		},
		"Error returned by Storer.Copy": {
			Files:   map[string]string{"old-1": "new-1"},
			OwnerID: sourceID,
			CopyErr: assert.AnError,
			Fetches: 1,
			Inserts: 1,
			Copies:  1,
		},
		"Successful copy": {
			Files:   map[string]string{"old-1": "new-1"},
			OwnerID: sourceID,
			Fetches: 1,
			Inserts: 1,
			Copies:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchDocumentFileFunc: func(_ context.Context, id, organizationID string) (*file.File, error) {
					f := file.NewFile(id, file.LocationComment, file.Key(organizationID, sourceID, id), c.OwnerID, organizationID, "shot.png", 1024, "image/png")

					return &f, c.FetchErr
				},
				InsertDocumentFileFunc: func(context.Context, file.File) error { return c.InsertErr },
			}
			storer := &StorerMock{CopyFunc: func(context.Context, string, string, string, string) error { return c.CopyErr }}

			m, _ := newTestManager(db)
			m.storer = storer

			m.copyFiles(t.Context(), c.Files, sourceID, doc)

			assert.Len(t, db.FetchDocumentFileCalls(), c.Fetches)
			require.Len(t, db.InsertDocumentFileCalls(), c.Inserts)
			require.Len(t, storer.CopyCalls(), c.Copies)

			// the copy owns its row, keyed under the new document.
			for _, call := range db.InsertDocumentFileCalls() {
				assert.Equal(t, "new-1", call.F.ID)
				assert.Equal(t, file.LocationComment, call.F.Location)
				assert.Equal(t, file.Key("org1", doc.ID, "new-1"), call.F.StorageKey)
				assert.Equal(t, null.ValueFrom(doc.ID), call.F.DocumentID)
			}

			for _, call := range storer.CopyCalls() {
				assert.Equal(t, file.Folder("org1", sourceID)+"/", call.SrcFolder)
				assert.Equal(t, "old-1", call.SrcID)
				assert.Equal(t, file.Folder("org1", doc.ID)+"/", call.DstFolder)
				assert.Equal(t, "new-1", call.DstID)
			}
		})
	}
}

func Test_Manager_MoveDocument(t *testing.T) {
	t.Parallel()

	from, to := null.ValueFrom(xid.New()), null.ValueFrom(xid.New())
	doc := testDocument(from)
	siblingID := xid.New()

	// siblings serves the children of the parent, the document last.
	siblings := func(context.Context, null.Value[xid.ID], string) (document.Summaries, error) {
		return document.Summaries{{ID: siblingID}, {ID: doc.ID}}, nil
	}

	cc := map[string]struct {
		Tx        *TxMock
		BeginErr  error
		Role      access.Role
		ParentID  null.Value[xid.ID]
		SortIndex null.Value[int]
		Locks     int
		Moves     int
		Sorted    document.Summaries
		Commits   int
		Changes   []string
		Err       error
	}{
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: assert.AnError,
			ParentID: to,
			Err:      assert.AnError,
		},
		"Error returned by Tx.LockOrganization": {
			Tx:       &TxMock{LockOrganizationFunc: func(context.Context, string) error { return assert.AnError }},
			Role:     access.RoleAdmin,
			ParentID: to,
			Locks:    1,
			Err:      assert.AnError,
		},
		"Document the member may not move": {
			Tx:       &TxMock{},
			Role:     access.RoleEditor,
			ParentID: to,
			Locks:    1,
			Err:      access.ErrInsufficientRole,
		},
		// a reorder is refused the same way as a move, when the document
		// has left the parent it was read under.
		"Error returned by Tx.UpdateDocumentParentID": {
			Tx: &TxMock{
				UpdateDocumentParentIDFunc: func(context.Context, activity.Actor, xid.ID, null.Value[xid.ID], null.Value[xid.ID], string) error {
					return document.ErrParentChanged
				},
			},
			Role:      access.RoleAdmin,
			ParentID:  from,
			SortIndex: null.ValueFrom(0),
			Locks:     1,
			Moves:     1,
			Err:       document.ErrParentChanged,
		},
		"Position outside the list": {
			Tx:        &TxMock{FetchDocumentTreeByDocumentParentIDFunc: siblings},
			Role:      access.RoleAdmin,
			ParentID:  to,
			SortIndex: null.ValueFrom(2),
			Locks:     1,
			Moves:     1,
			Err:       document.ErrInvalidSortIndex,
		},
		"Error returned by Tx.Commit": {
			Tx:       &TxMock{CommitFunc: func() error { return assert.AnError }},
			Role:     access.RoleAdmin,
			ParentID: to,
			Locks:    1,
			Moves:    1,
			Commits:  1,
			Err:      assert.AnError,
		},
		"Successful move without a position": {
			Tx:       &TxMock{},
			Role:     access.RoleAdmin,
			ParentID: to,
			Locks:    1,
			Moves:    1,
			Commits:  1,
			Changes:  []string{"tree org1", "access org1 " + doc.ID.String(), "tags org1"},
		},
		"Successful move to a position": {
			Tx:        &TxMock{FetchDocumentTreeByDocumentParentIDFunc: siblings},
			Role:      access.RoleAdmin,
			ParentID:  to,
			SortIndex: null.ValueFrom(0),
			Locks:     1,
			Moves:     1,
			Sorted:    document.Summaries{{ID: doc.ID}, {ID: siblingID}},
			Commits:   1,
			Changes:   []string{"tree org1", "access org1 " + doc.ID.String(), "tags org1"},
		},
		// the document keeps its rules, so only the tree changes.
		"Successful reorder": {
			Tx:        &TxMock{FetchDocumentTreeByDocumentParentIDFunc: siblings},
			Role:      access.RoleEditor,
			ParentID:  from,
			SortIndex: null.ValueFrom(0),
			Locks:     1,
			Moves:     1,
			Sorted:    document.Summaries{{ID: doc.ID}, {ID: siblingID}},
			Commits:   1,
			Changes:   []string{"tree org1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubAccess(c.Tx, c.Role)
			c.Tx.FetchAccessIndexFunc = stubAccessIndex(doc.ID, siblingID)

			m, changes := newTestManager(&DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)})

			err := m.MoveDocument(t.Context(), _actor, doc, c.ParentID, c.SortIndex)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Tx.LockOrganizationCalls(), c.Locks)
			assert.Len(t, c.Tx.RollbackCalls(), c.Locks)
			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Equal(t, c.Changes, *changes)

			for _, call := range c.Tx.FetchOrganizationMemberRoleCalls() {
				assert.Equal(t, "u1", call.UserID)
				assert.Equal(t, "org1", call.OrganizationID)
			}

			moves := c.Tx.UpdateDocumentParentIDCalls()
			require.Len(t, moves, c.Moves)

			for _, mv := range moves {
				assert.Equal(t, _actor, mv.Actor)
				assert.Equal(t, doc.ID, mv.ID)
				assert.Equal(t, from, mv.FromID)
				assert.Equal(t, c.ParentID, mv.ToID)
				assert.Equal(t, "org1", mv.OrganizationID)
			}

			var sorted document.Summaries
			for _, call := range c.Tx.UpdateDocumentTreeCalls() {
				sorted = call.Ss
			}

			assert.Equal(t, c.Sorted, sorted)
		})
	}
}

func Test_sortDocument(t *testing.T) {
	t.Parallel()

	parentID := null.ValueFrom(xid.New())
	doc := testDocument(parentID)
	siblingID, hiddenID := xid.New(), xid.New()

	cc := map[string]struct {
		Tx        *TxMock
		Siblings  document.Summaries
		SortIndex int
		Updates   int
		Sorted    document.Summaries
		Err       error
	}{
		"Error returned by Tx.FetchDocumentTreeByDocumentParentID": {
			Tx: &TxMock{
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (document.Summaries, error) {
					return nil, assert.AnError
				},
			},
			Err: assert.AnError,
		},
		"Error returned by Tx.FetchAccessIndex": {
			Tx: &TxMock{
				FetchAccessIndexFunc: func(context.Context, string) (access.Index, error) { return access.Index{}, assert.AnError },
			},
			Err: assert.AnError,
		},
		"Document that is not a child of the parent": {
			Tx:       &TxMock{},
			Siblings: document.Summaries{{ID: siblingID}},
			Err:      errutil.ErrNotFound,
		},
		"Error returned by Tx.UpdateDocumentTree": {
			Tx: &TxMock{
				UpdateDocumentTreeFunc: func(context.Context, document.Summaries, string) error { return assert.AnError },
			},
			Siblings: document.Summaries{{ID: siblingID}, {ID: doc.ID}},
			Updates:  1,
			Sorted:   document.Summaries{{ID: doc.ID}, {ID: siblingID}},
			Err:      assert.AnError,
		},
		// the user puts the document first among the two they are shown.
		"Successful sort keeps a hidden sibling in place": {
			Tx:       &TxMock{},
			Siblings: document.Summaries{{ID: hiddenID}, {ID: siblingID}, {ID: doc.ID}},
			Updates:  1,
			Sorted:   document.Summaries{{ID: hiddenID}, {ID: doc.ID}, {ID: siblingID}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubAccess(c.Tx, access.RoleEditor)

			if c.Tx.FetchDocumentTreeByDocumentParentIDFunc == nil {
				c.Tx.FetchDocumentTreeByDocumentParentIDFunc = func(context.Context, null.Value[xid.ID], string) (document.Summaries, error) {
					return c.Siblings, nil
				}
			}

			if c.Tx.FetchAccessIndexFunc == nil {
				c.Tx.FetchAccessIndexFunc = stubAccessIndex(doc.ID, siblingID)
			}

			err := sortDocument(t.Context(), c.Tx, "u1", doc, parentID, c.SortIndex)
			testutil.AssertEqualError(t, c.Err, err)

			fetches := c.Tx.FetchDocumentTreeByDocumentParentIDCalls()
			require.Len(t, fetches, 1)
			assert.Equal(t, parentID, fetches[0].ParentID)
			assert.Equal(t, "org1", fetches[0].OrganizationID)

			updates := c.Tx.UpdateDocumentTreeCalls()
			require.Len(t, updates, c.Updates)

			for _, u := range updates {
				assert.Equal(t, c.Sorted, u.Ss)
				assert.Equal(t, "org1", u.OrganizationID)
			}
		})
	}
}

func Test_Manager_DeleteDocument(t *testing.T) {
	t.Parallel()

	id, childID := xid.New(), xid.New()

	cc := map[string]struct {
		Tx         *TxMock
		BeginErr   error
		Role       access.Role
		EnqueueErr error
		Locks      int
		Deletes    int
		Jobs       []search.Job
		Commits    int
		Changes    []string
		Err        error
	}{
		"Error returned by DB.BeginTx": {
			Tx:       &TxMock{},
			BeginErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Document the member may not delete": {
			Tx:    &TxMock{},
			Role:  access.RoleViewer,
			Locks: 1,
			Err:   access.ErrRestrictedSubtree,
		},
		"Error returned by Tx.DeleteDocument": {
			Tx: &TxMock{
				DeleteDocumentFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) { return nil, assert.AnError },
			},
			Role:    access.RoleAdmin,
			Locks:   1,
			Deletes: 1,
			Err:     assert.AnError,
		},
		"Error returned by SearchQueue.Enqueue": {
			Tx:         &TxMock{},
			Role:       access.RoleAdmin,
			EnqueueErr: assert.AnError,
			Locks:      1,
			Deletes:    1,
			Jobs:       []search.Job{search.DocumentScope("org1", id)},
			Err:        assert.AnError,
		},
		"Error returned by Tx.Commit": {
			Tx:      &TxMock{CommitFunc: func() error { return assert.AnError }},
			Role:    access.RoleAdmin,
			Locks:   1,
			Deletes: 1,
			Jobs:    []search.Job{search.DocumentScope("org1", id), search.DocumentScope("org1", childID)},
			Commits: 1,
			Err:     assert.AnError,
		},
		"Successful delete": {
			Tx:      &TxMock{},
			Role:    access.RoleAdmin,
			Locks:   1,
			Deletes: 1,
			Jobs:    []search.Job{search.DocumentScope("org1", id), search.DocumentScope("org1", childID)},
			Commits: 1,
			Changes: []string{"tree org1", "tags org1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			stubAccess(c.Tx, c.Role)
			c.Tx.FetchSubtreeAccessFunc = func(context.Context, xid.ID, string) (access.Subtree, error) {
				return access.Subtree{Rules: []access.Rules{{Everyone: c.Role}}}, nil
			}

			if c.Tx.DeleteDocumentFunc == nil {
				c.Tx.DeleteDocumentFunc = func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return []xid.ID{id, childID}, nil
				}
			}

			queue := &SearchQueueMock{
				EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error { return c.EnqueueErr },
			}

			m, changes := newTestManager(&DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)})
			m.searchQueue = queue

			err := m.DeleteDocument(t.Context(), _actor, id, "org1")
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Tx.LockOrganizationCalls(), c.Locks)
			assert.Len(t, c.Tx.RollbackCalls(), c.Locks)
			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Equal(t, c.Changes, *changes)

			for _, call := range c.Tx.FetchSubtreeAccessCalls() {
				assert.Equal(t, id, call.DocumentID)
				assert.Equal(t, "org1", call.OrganizationID)
			}

			deletes := c.Tx.DeleteDocumentCalls()
			require.Len(t, deletes, c.Deletes)

			for _, d := range deletes {
				assert.Equal(t, id, d.ID)
				assert.Equal(t, "org1", d.OrganizationID)
			}

			jobs := queue.EnqueueCalls()
			require.Len(t, jobs, len(c.Jobs))

			for i, j := range jobs {
				assert.Same(t, c.Tx, j.Tx)
				assert.Equal(t, c.Jobs[i], j.J)
			}
		})
	}
}

func Test_InsertDocument(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tx       *TxMock
		ParentID null.Value[xid.ID]
		Records  int
		Rules    int
		Err      error
	}{
		"Error returned by Tx.InsertDocument": {
			Tx:  &TxMock{InsertDocumentFunc: func(context.Context, document.Document) error { return assert.AnError }},
			Err: assert.AnError,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			Tx:      &TxMock{InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error { return assert.AnError }},
			Records: 1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.ReplaceDocumentRules": {
			Tx:      &TxMock{ReplaceDocumentRulesFunc: func(context.Context, activity.Actor, access.Rules, string) error { return assert.AnError }},
			Records: 1,
			Rules:   1,
			Err:     assert.AnError,
		},
		"Nested document inherits its rules": {
			Tx:       &TxMock{},
			ParentID: null.ValueFrom(xid.New()),
			Records:  1,
		},
		"Top-level document gets its creator's rules": {
			Tx:      &TxMock{},
			Records: 1,
			Rules:   1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			doc := testDocument(c.ParentID)

			err := InsertDocument(t.Context(), c.Tx, &SearchQueueMock{}, _actor, doc)
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, c.Tx.InsertDocumentCalls(), 1)
			assert.Equal(t, doc, c.Tx.InsertDocumentCalls()[0].Doc)

			require.Len(t, c.Tx.InsertDocumentActivityEntriesCalls(), c.Records)

			for _, call := range c.Tx.InsertDocumentActivityEntriesCalls() {
				require.Len(t, call.Entries, 1)
				assert.Equal(t, activity.TypeDocumentCreated, call.Entries[0].Type)
				assert.Equal(t, _actor, call.Entries[0].Actor)
			}

			require.Len(t, c.Tx.ReplaceDocumentRulesCalls(), c.Rules)

			for _, call := range c.Tx.ReplaceDocumentRulesCalls() {
				assert.Equal(t, _actor, call.Actor)
				assert.Equal(t, access.CreatorRules(doc.ID, "u1"), call.Rules)
				assert.Equal(t, "org1", call.OrganizationID)
			}
		})
	}
}

func Test_recordDocument(t *testing.T) {
	t.Parallel()

	doc := testDocument(null.Value[xid.ID]{})
	entry := activity.NewDocumentCreated(_actor, doc)

	cc := map[string]struct {
		HistoryErr error
		EntriesErr error
		EnqueueErr error
		Entries    int
		Jobs       int
		Err        error
	}{
		"Error returned by Tx.RecordDocumentBranchHistoryEntry": {
			HistoryErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by Tx.InsertDocumentActivityEntries": {
			EntriesErr: assert.AnError,
			Entries:    1,
			Err:        assert.AnError,
		},
		"Error returned by SearchQueue.Enqueue": {
			EnqueueErr: assert.AnError,
			Entries:    1,
			Jobs:       1,
			Err:        assert.AnError,
		},
		"Successful record": {
			Entries: 1,
			Jobs:    1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
					return xid.New(), c.HistoryErr
				},
				InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error { return c.EntriesErr },
			}
			queue := &SearchQueueMock{EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error { return c.EnqueueErr }}

			err := recordDocument(t.Context(), tx, queue, doc, entry)
			testutil.AssertEqualError(t, c.Err, err)

			// the first content is a boundary entry, so a later edit does
			// not replace it.
			require.Len(t, tx.RecordDocumentBranchHistoryEntryCalls(), 1)
			history := tx.RecordDocumentBranchHistoryEntryCalls()[0]
			assert.Equal(t, doc.BranchID, history.BranchID)
			assert.Equal(t, "org1", history.OrganizationID)
			assert.Equal(t, null.StringFrom("u1"), history.By)
			assert.True(t, history.Boundary)

			require.Len(t, tx.InsertDocumentActivityEntriesCalls(), c.Entries)

			for _, call := range tx.InsertDocumentActivityEntriesCalls() {
				assert.Equal(t, []activity.Entry{entry}, call.Entries)
			}

			require.Len(t, queue.EnqueueCalls(), c.Jobs)

			for _, call := range queue.EnqueueCalls() {
				assert.Same(t, tx, call.Tx)
				assert.Equal(t, search.BranchScope("org1", doc.ID, doc.BranchID), call.J)
			}
		})
	}
}

// newTestManager returns a manager over db and the changes it announces,
// in order.
func newTestManager(db DB) (*Manager, *[]string) {
	var changes []string

	m := NewManager(
		slog.New(slog.DiscardHandler),
		db,
		&HookManagerMock{},
		&SearchQueueMock{},
		&StorerMock{},
		&ContentCheckerMock{},
		Options{AppURL: "https://app.test", PublicURL: "https://api.test"},
	)
	m.BindTreeChange(func(organizationID string) { changes = append(changes, "tree "+organizationID) })
	m.BindTagTreeChange(func(organizationID string) { changes = append(changes, "tags "+organizationID) })
	m.BindAccessChange(func(_ context.Context, organizationID string, documentID xid.ID) {
		changes = append(changes, "access "+organizationID+" "+documentID.String())
	})

	return m, &changes
}

// testDocument returns a document under the parent.
func testDocument(parentID null.Value[xid.ID]) document.Document {
	return document.Document{ID: xid.New(), ParentID: parentID, OrganizationID: "org1", BranchID: xid.New()}
}

// stubAccess makes the user a member who holds role on every document.
func stubAccess(tx *TxMock, role access.Role) {
	tx.FetchOrganizationMemberRoleFunc = func(context.Context, string, string) (org.Role, error) {
		return org.RoleMember, nil
	}
	tx.FetchDocumentRulesFunc = func(context.Context, xid.ID, string) (access.Rules, error) {
		return access.Rules{Everyone: role}, nil
	}
}

// stubAccessIndex shows everyone the given top-level documents and no other.
func stubAccessIndex(ids ...xid.ID) func(context.Context, string) (access.Index, error) {
	ix := access.Index{Parents: map[xid.ID]null.Value[xid.ID]{}, Rules: map[xid.ID]access.Rules{}}

	for _, id := range ids {
		ix.Parents[id] = null.Value[xid.ID]{}
		ix.Rules[id] = access.Rules{Everyone: access.RoleViewer}
	}

	return func(context.Context, string) (access.Index, error) { return ix, nil }
}

// assertParentChecked checks that the user's role on the parent was read
// in the transaction, after the lock, when checked is set.
func assertParentChecked(t *testing.T, tx *TxMock, parentID xid.ID, checked bool) {
	t.Helper()

	if !checked {
		assert.Empty(t, tx.LockOrganizationCalls())
		assert.Empty(t, tx.RollbackCalls())

		return
	}

	require.Len(t, tx.LockOrganizationCalls(), 1)
	assert.Equal(t, "org1", tx.LockOrganizationCalls()[0].OrganizationID)
	require.Len(t, tx.FetchOrganizationMemberRoleCalls(), 1)
	assert.Equal(t, "u1", tx.FetchOrganizationMemberRoleCalls()[0].UserID)
	require.Len(t, tx.FetchDocumentRulesCalls(), 1)
	assert.Equal(t, parentID, tx.FetchDocumentRulesCalls()[0].DocumentID)
	assert.Len(t, tx.RollbackCalls(), 1)
}
