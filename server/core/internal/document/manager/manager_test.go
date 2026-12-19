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

// newTestManager returns a manager over db and the tree changes it
// announces, in order.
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
