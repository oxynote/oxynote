package tools

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/apps/github"
	"github.com/oxynote/oxynote/server/core/internal/apps/webchange"
	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	"github.com/oxynote/oxynote/server/core/internal/datasource"
	datasourceMock "github.com/oxynote/oxynote/server/core/internal/datasource/_mock"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/hook"
	"github.com/oxynote/oxynote/server/core/internal/document/hook/processor"
	"github.com/oxynote/oxynote/server/core/internal/org"
	"github.com/oxynote/oxynote/server/core/internal/search"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.IgnoreBleveWorkers())
}

// _testDocID is the document id the tool tests address; _nestedDocID is
// the document under it.
var (
	_testDocID   = xid.New()
	_nestedDocID = xid.New()
)

// _testTagID is the tag id the tag tool tests address; _otherTagID is
// the second tag every tag stub lists, and _unknownTagID names none.
var (
	_testTagID    = xid.New()
	_otherTagID   = xid.New()
	_unknownTagID = xid.New()
)

// _stubTagName and _stubTagColor are what the stubbed tag lookups answer
// with for _testTagID.
const (
	_stubTagName  = "Production"
	_stubTagColor = "green"
)

// _testActor is who the test session's writes are credited to.
var _testActor = activity.MCPActor("user", "client")

// testDeps builds session wiring with don't-care dependencies. Pass the
// mocks a test cares about; nil leaves a don't-care in place.
func testDeps(db *DBMock, applier *EditApplierMock, tree *TreeNotifierMock) *Deps {
	if db == nil {
		db = &DBMock{}
	}

	if applier == nil {
		applier = &EditApplierMock{}
	}

	stubAccess(db)

	// a deployment without the GitHub app refuses every call that would
	// reach GitHub.
	gh, err := github.NewManager(nil, github.Options{})
	if err != nil {
		panic(err)
	}

	d := &Deps{
		log:         slog.New(slog.DiscardHandler),
		db:          db,
		search:      &SearcherMock{},
		searchQueue: &SearchQueueMock{},
		runners: &DataSourceRunnersMock{
			RunnerFunc: func(datasource.DataSource) datasource.Runner {
				return &datasourceMock.Runner{}
			},
		},
		githubMan:       gh,
		webchangeClient: webchange.NewClient("", ""),
		hookMan:         stubHookManager(),
		variableMan:     stubVariableManager(),
		applier:         applier,
		realtime:        &ConnectionResetterMock{},
		offload:         &offloadReaderMock{},
		bases:           stubBaseStore(),
		orgID:           "org",
		actor:           _testActor,
	}

	// a nil notifier is a real case, since NotifyTreeChange then does
	// nothing, so it is only wired when a test asks for it.
	if tree != nil {
		d.tree = tree
	}

	return d
}

// stubAccess lets the session's user edit the test document and the one
// nested under it, and manage every resource. A read the test stubbed itself
// stays as it is.
func stubAccess(db *DBMock) {
	if db.FetchOrganizationMemberRoleFunc == nil {
		db.FetchOrganizationMemberRoleFunc = stubMemberRole(nil)
	}

	if db.FetchDocumentRulesFunc == nil {
		db.FetchDocumentRulesFunc = stubRules(access.RoleEditor, nil)
	}

	if db.FetchAccessIndexFunc == nil {
		db.FetchAccessIndexFunc = stubAccessIndex(access.Index{
			Parents: map[xid.ID]null.Value[xid.ID]{_testDocID: {}, _nestedDocID: {}},
			Rules: map[xid.ID]access.Rules{
				_testDocID:   {Everyone: access.RoleEditor},
				_nestedDocID: {Everyone: access.RoleEditor},
			},
		}, nil)
	}

	if db.CanManageResourceFunc == nil {
		db.CanManageResourceFunc = stubManager(nil)
	}
}

// stubMemberRole makes every user a member, or fails with err.
func stubMemberRole(err error) func(context.Context, string, string) (org.Role, error) {
	return func(context.Context, string, string) (org.Role, error) {
		return org.RoleMember, err
	}
}

// stubRules gives everyone the role on every document, or fails with err.
func stubRules(everyone access.Role, err error) func(context.Context, xid.ID, string) (access.Rules, error) {
	return func(context.Context, xid.ID, string) (access.Rules, error) {
		return access.Rules{Everyone: everyone}, err
	}
}

// stubAccessIndex answers with the index, or fails with err.
func stubAccessIndex(ix access.Index, err error) func(context.Context, string) (access.Index, error) {
	return func(context.Context, string) (access.Index, error) {
		return ix, err
	}
}

// stubManager makes every user manage every resource, or fails with err.
func stubManager(err error) func(context.Context, access.Resource, string, string) (bool, error) {
	return func(context.Context, access.Resource, string, string) (bool, error) {
		return err == nil, err
	}
}

// assertMemberRead checks that every member lookup was for the session's
// user and organization.
func assertMemberRead(t *testing.T, calls []struct {
	Ctx            context.Context
	OrganizationID string
	UserID         string
},
) {
	t.Helper()

	for _, call := range calls {
		assert.Equal(t, "user", call.UserID)
		assert.Equal(t, "org", call.OrganizationID)
	}
}

// assertResourceCall checks the one resource check the session made.
func assertResourceCall(t *testing.T, db *DBMock, resource access.Resource) {
	t.Helper()

	rr := db.CanManageResourceCalls()
	require.Len(t, rr, 1)
	assert.Equal(t, "user", rr[0].UserID)
	assert.Equal(t, "org", rr[0].OrganizationID)
	assert.Equal(t, resource, rr[0].Resource)
}

// stubBaseStore answers every base lookup with stubContentRoot, as if the
// caller had just read it.
func stubBaseStore() *BaseStoreMock {
	return &BaseStoreMock{
		GetFunc: func(context.Context, string) (*document.RootBlock, error) {
			content := stubContentRoot()

			return &content, nil
		},
	}
}

// requiredArgs builds the smallest payload the named tool's Decode
// accepts: every required argument, each with a value its type takes.
func requiredArgs(t *testing.T, name Name) string {
	t.Helper()

	e, ok := New(testDeps(nil, nil, nil)).Entry(name)
	require.True(t, ok, "%s is not in the registry", name)

	vals := map[string]any{}

	for _, key := range e.Info.Required {
		switch key {
		case "document_id", "data_source_id":
			vals[key] = _testDocID.String()
		case "tag_id":
			vals[key] = _testTagID.String()
		case "hook_id":
			vals[key] = _testHookID.String()
		case "group_id":
			vals[key] = _testVariableGroupID.String()
		case "variable_id":
			vals[key] = _testVariableID.String()
		case "type":
			vals[key] = string(variable.TypeText)
		case "settings":
			// the stubbed hook is a scheduled reminder.
			vals[key] = map[string]any{"type": string(hook.TypeScheduledReminder), "schedule": _stubSchedule}
		case "color":
			vals[key] = "green"
		case "sort_index":
			vals[key] = 0
		case "assigned":
			vals[key] = true
		case "content":
			vals[key] = "<p>x</p>"
		case "position":
			// a position beside a block needs the reference the tool
			// requires; one that requires no reference takes an end.
			vals[key] = string(_positionEnd)
			if slices.Contains(e.Info.Required, "reference_block_uid") {
				vals[key] = string(_positionAfter)
			}
		case "branch_id":
			vals[key] = _stubMainBranchID.String()
		case "block_uid":
			// a block the stubbed document holds, since a replace checks
			// its markup against it before anything is shown.
			vals[key] = "a"
		case "reference_block_uid":
			// distinct from the "x" other uid keys take, so a payload
			// naming both a block and a reference is not a self-move.
			vals[key] = "r"
		case "matchers":
			vals[key] = []string{"up"}
		default:
			vals[key] = "x"
		}
	}

	// update_document, update_tag and update_variable_group require
	// nothing beyond their target, but refuse a call that changes
	// nothing; a name is the smallest change.
	if name == NameUpdateDocument || name == NameUpdateTag || name == NameUpdateVariableGroup {
		vals["name"] = "x"
	}

	// set_variable_value needs a value unless it resets one, which a
	// schema's required list cannot say. A reset is the smallest call.
	if name == NameSetVariableValue {
		vals["default"] = true
	}

	raw, err := json.Marshal(vals)
	require.NoError(t, err)

	return string(raw)
}

// offloadReaderMock is a stub offload reader; the offload tool's own
// test replaces it.
type offloadReaderMock struct {
	// read answers every retrieval.
	read func(path string) (string, error)
}

// Read returns the stubbed payload.
func (m *offloadReaderMock) Read(_ context.Context, path string) (string, error) {
	if m.read == nil {
		return "", nil
	}

	return m.read(path)
}

// _stubDocumentName is the display name every stubbed document lookup
// answers with, so a tool can resolve and name its target.
const _stubDocumentName = "Runbook"

// stubDocumentDB answers every document lookup with a resolvable
// document, so a tool can name its target.
func stubDocumentDB() *DBMock {
	return &DBMock{
		FetchDocumentFunc: func(_ context.Context, id xid.ID, orgID, branchName string) (*document.Document, error) {
			return stubBranchDocument(id, orgID, _stubMainBranchID, branchName), nil
		},
		// the stub has the two branches its listing names and no other,
		// and the draft belongs to the test document alone.
		FetchDocumentByBranchIDFunc: func(_ context.Context, branchID xid.ID, orgID string) (*document.Document, error) {
			switch branchID {
			case _stubMainBranchID:
				return stubBranchDocument(_testDocID, orgID, branchID, document.DefaultBranch), nil
			case _stubBranchID:
				return stubBranchDocument(_testDocID, orgID, branchID, _stubBranchName), nil
			default:
				return nil, errutil.ErrNotFound
			}
		},
		FetchDocumentBranchesFunc: stubBranches(false, false),
		FetchTagTreeFunc: func(context.Context, string, string) (tag.Summaries, error) {
			return stubTagTree(), nil
		},
		// a tag fetch knows only the test tag.
		FetchTagFunc: func(_ context.Context, id xid.ID, orgID string) (*tag.Tag, error) {
			if id != _testTagID {
				return nil, errutil.ErrNotFound
			}

			return &tag.Tag{ID: id, OrganizationID: orgID, TagName: _stubTagName, Color: _stubTagColor}, nil
		},
		FetchDocumentHookFunc: func(_ context.Context, id xid.ID, _ string) (*hook.Hook, error) {
			if id != _testHookID {
				return nil, errutil.ErrNotFound
			}

			return stubHook(), nil
		},
	}
}

// stubHook builds the hook every hook stub answers with.
func stubHook() *hook.Hook {
	return &hook.Hook{
		ID:             _testHookID,
		Type:           hook.TypeScheduledReminder,
		DocumentID:     null.ValueFrom(_testDocID),
		OrganizationID: null.StringFrom("org"),
		BranchID:       null.ValueFrom(_stubBranchID),
		Settings:       processor.Settings(`{"duration":"custom","schedule":"2030-01-01T00:00:00Z"}`),
		State:          null.ValueFrom(processor.State(`{}`)),
		Status:         processor.StatusActive,
		CreatedAt:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

// _testHookID is the hook id the hook tool tests address; _unknownHookID
// names none.
var (
	_testHookID    = xid.New()
	_unknownHookID = xid.New()
)

// stubTagDB answers every tag and document lookup, and accepts every
// tag write. err, when set, is what the tag tree lookup fails with.
func stubTagDB(err error) *DBMock {
	db := stubDocumentDB()

	if err != nil {
		db.FetchTagTreeFunc = func(context.Context, string, string) (tag.Summaries, error) {
			return nil, err
		}
	}

	return db
}

// stubTagTree is a tag tree of two tags: the test tag, carried by the
// test document, and a hidden one carried by nothing.
func stubTagTree() tag.Summaries {
	return tag.Summaries{
		{
			ID:      _testTagID,
			TagName: _stubTagName,
			Color:   _stubTagColor,
			Documents: document.Summaries{{
				ID:              _testDocID,
				DocumentName:    _stubDocumentName,
				DefaultBranchID: _stubMainBranchID,
				Children:        document.Summaries{{ID: _nestedDocID, DocumentName: "Nested"}},
			}},
		},
		{
			ID:        _otherTagID,
			TagName:   "Staging",
			Color:     "orange",
			Hidden:    true,
			Documents: document.Summaries{},
		},
	}
}

// stubBranchDocument builds the document the stubs answer with, on the
// named branch.
func stubBranchDocument(id xid.ID, orgID string, branchID xid.ID, branchName string) *document.Document {
	return &document.Document{
		BranchID:       branchID,
		BranchName:     branchName,
		DocumentName:   _stubDocumentName,
		Default:        branchName == document.DefaultBranch,
		ID:             id,
		OrganizationID: orgID,
	}
}

// stubBranches answers a branch listing with the default branch and one
// named draft, each protected when told so.
func stubBranches(mainProtected, draftProtected bool) func(context.Context, xid.ID, string) ([]document.BranchSummary, error) {
	return func(context.Context, xid.ID, string) ([]document.BranchSummary, error) {
		return []document.BranchSummary{
			{BranchID: _stubMainBranchID, BranchName: document.DefaultBranch, Default: true, Protected: mainProtected},
			{BranchID: _stubBranchID, BranchName: _stubBranchName, Protected: draftProtected},
		}, nil
	}
}

// _stubSchedule is the schedule every scheduled-reminder argument stub
// carries, far enough ahead that a reset leaves it untriggered.
const _stubSchedule = "2030-01-01T00:00:00Z"

// _stubBranchName is the non-default branch every branch stub lists.
const _stubBranchName = "draft"

// _stubMainBranchID and _stubBranchID are the ids of the two branches
// every branch stub lists; _unknownBranchID names no branch of any
// document.
var (
	_stubMainBranchID = xid.New()
	_stubBranchID     = xid.New()
	_unknownBranchID  = xid.New()
)

// protectedDocumentDB answers with a document whose branch is
// protected, which is the one branch a tool's write may not reach.
func protectedDocumentDB() *DBMock {
	return &DBMock{
		FetchDocumentFunc: func(_ context.Context, id xid.ID, orgID, branchName string) (*document.Document, error) {
			doc := stubBranchDocument(id, orgID, _stubMainBranchID, branchName)
			doc.Protected = true

			return doc, nil
		},
		FetchDocumentByBranchIDFunc: func(_ context.Context, branchID xid.ID, orgID string) (*document.Document, error) {
			doc := stubBranchDocument(_testDocID, orgID, branchID, document.DefaultBranch)
			doc.Protected = true

			return doc, nil
		},
		FetchDocumentBranchesFunc: stubBranches(true, false),
	}
}

// failingDocumentDB refuses every document lookup.
func failingDocumentDB() *DBMock {
	return &DBMock{
		FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*document.Document, error) {
			return nil, assert.AnError
		},
		FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
			return nil, assert.AnError
		},
	}
}

// stubApplier accepts every edit it is handed.
func stubApplier() *EditApplierMock {
	return &EditApplierMock{
		ApplyFunc: func(_ context.Context, _, _ xid.ID, _ []edit.Operation, _ activity.Actor, _ bool) (edit.Result, error) {
			return edit.Result{Errors: []edit.OpError{}}, nil
		},
	}
}

func Test_NewDeps(t *testing.T) {
	t.Parallel()

	gh, err := github.NewManager(nil, github.Options{})
	require.NoError(t, err)

	var (
		db             = &DBMock{}
		searcher       = &SearcherMock{}
		runner         = &datasourceMock.Runner{}
		applier        = &EditApplierMock{}
		realtime       = &ConnectionResetterMock{}
		tree           = &TreeNotifierMock{}
		tags           = &TagNotifierMock{}
		documentAccess = &AccessNotifierMock{}
		offload        = &offloadReaderMock{}
		bases          = &BaseStoreMock{}
		wc             = webchange.NewClient("", "")
		hookMan        = &HookManagerMock{}
		varMan         = &VariableManagerMock{}
	)

	runners := &DataSourceRunnersMock{
		RunnerFunc: func(datasource.DataSource) datasource.Runner { return runner },
	}

	queue := &SearchQueueMock{}

	d := NewDeps(
		slog.New(slog.DiscardHandler),
		db,
		searcher,
		queue,
		runners,
		gh,
		wc,
		hookMan,
		varMan,
		applier,
		realtime,
		tree,
		tags,
		documentAccess,
		offload,
		bases,
		"org",
		_testActor,
	)
	require.NotNil(t, d)

	assert.NotNil(t, d.log)
	assert.Same(t, db, d.db)
	assert.Same(t, searcher, d.search)
	assert.Same(t, queue, d.searchQueue)
	assert.Same(t, runners, d.runners)
	assert.Same(t, gh, d.githubMan)
	assert.Same(t, wc, d.webchangeClient)
	assert.Same(t, hookMan, d.hookMan)
	assert.Same(t, varMan, d.variableMan)
	assert.Same(t, applier, d.applier)
	assert.Same(t, realtime, d.realtime)
	assert.Same(t, tree, d.tree)
	assert.Same(t, tags, d.tags)
	assert.Same(t, documentAccess, d.documentAccess)
	assert.Same(t, offload, d.offload)
	assert.Same(t, bases, d.bases)
	assert.Equal(t, "org", d.orgID)
	assert.Equal(t, _testActor, d.actor)
}

func Test_Deps_newInput(t *testing.T) {
	t.Parallel()

	d := testDeps(nil, nil, nil)
	ctx := t.Context()

	i := d.newInput(ctx, NameGetDocument)
	require.NotNil(t, i)

	assert.Same(t, d, i.Deps)
	assert.Equal(t, NameGetDocument, i.name)
	assert.Equal(t, ctx, i.Context())
	assert.Equal(t, "org", i.orgID)
	assert.Equal(t, _testActor, i.actor)
}

func Test_input_IsMember(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		RoleErr error
		Result  bool
		Err     error
	}{
		"Error returned by DB.FetchOrganizationMemberRole": {RoleErr: assert.AnError, Err: assert.AnError},
		"User is no longer a member":                       {RoleErr: sql.ErrNoRows},
		"User is a member":                                 {Result: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{FetchOrganizationMemberRoleFunc: stubMemberRole(c.RoleErr)}
			d := testDeps(db, nil, nil)

			res, err := d.newInput(t.Context(), NameSetVariableValue).IsMember()
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchOrganizationMemberRoleCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, "org", calls[0].OrganizationID)
			assert.Equal(t, "user", calls[0].UserID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_input_Context(t *testing.T) {
	t.Parallel()

	type callKey struct{}

	ctx := context.WithValue(t.Context(), callKey{}, "call")

	assert.Same(t, ctx, (&input{ctx: ctx}).Context())
}

func Test_input_OrganizationID(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "org", testDeps(nil, nil, nil).newInput(t.Context(), NameListTags).OrganizationID())
}

func Test_input_UserID(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "user", testDeps(nil, nil, nil).newInput(t.Context(), NameListTags).UserID())
}

func Test_input_ReadToolOutput(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Read   func(path string) (string, error)
		Result string
		Err    error
	}{
		"Error returned by OffloadReader.Read": {
			Read: func(string) (string, error) { return "", assert.AnError },
			Err:  assert.AnError,
		},
		"Stored output": {
			Read: func(path string) (string, error) {
				assert.Equal(t, "out/1", path)

				return `{"a":1}`, nil
			},
			Result: `{"a":1}`,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			d := testDeps(nil, nil, nil)
			d.offload = &offloadReaderMock{read: c.Read}

			res, err := d.newInput(t.Context(), NameReadToolOutput).ReadToolOutput("out/1")
			testutil.AssertEqualError(t, c.Err, err)

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_input_SearchDocumentBlocks(t *testing.T) {
	t.Parallel()

	visible, hidden := xid.New(), xid.New()

	cc := map[string]struct {
		IndexErr    error
		SearchErr   error
		Result      []search.Block
		SearchCalls int
		Err         error
	}{
		"Error returned by DB.FetchAccessIndex": {
			IndexErr: assert.AnError,
			Err:      assert.AnError,
		},
		// the searcher's answer passes through as it is, error included.
		"Error returned by Searcher.SearchDocumentBlocks": {
			SearchErr:   assert.AnError,
			Result:      []search.Block{{ID: "b1"}},
			SearchCalls: 1,
			Err:         assert.AnError,
		},
		"Matching blocks": {
			Result:      []search.Block{{ID: "b1"}},
			SearchCalls: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchAccessIndexFunc: stubAccessIndex(access.Index{
					Parents: map[xid.ID]null.Value[xid.ID]{visible: {}, hidden: {}},
					Rules: map[xid.ID]access.Rules{
						visible: {Everyone: access.RoleViewer},
						hidden:  {Everyone: access.RoleHidden},
					},
				}, c.IndexErr),
			}

			searcher := &SearcherMock{
				SearchDocumentBlocksFunc: func(context.Context, string, string, search.DocumentFilter, int) ([]search.Block, error) {
					return []search.Block{{ID: "b1"}}, c.SearchErr
				},
			}

			d := testDeps(db, nil, nil)
			d.search = searcher

			res, err := d.newInput(t.Context(), NameSearchDocuments).SearchDocumentBlocks("deploy", 5)
			testutil.AssertEqualError(t, c.Err, err)

			assertMemberRead(t, db.FetchOrganizationMemberRoleCalls())
			assert.Len(t, db.FetchAccessIndexCalls(), 1)

			ff := searcher.SearchDocumentBlocksCalls()
			require.Len(t, ff, c.SearchCalls)

			for _, f := range ff {
				assert.Equal(t, "org", f.OrganizationID)
				assert.Equal(t, "deploy", f.Query)
				assert.Equal(t, search.NewDocumentFilter([]xid.ID{visible}, []xid.ID{hidden}), f.Df)
				assert.Equal(t, 5, f.Limit)
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_input_FetchDataSource(t *testing.T) {
	t.Parallel()

	failing := &DBMock{
		FetchDataSourceFunc: func(context.Context, xid.ID, string) (*datasource.DataSource, error) {
			return nil, assert.AnError
		},
	}

	cc := map[string]struct {
		DB  *DBMock
		ID  xid.ID
		Err error
	}{
		"Error returned by db.FetchDataSource": {
			DB:  failing,
			ID:  _testDataSourceID,
			Err: fmt.Errorf("fetching data source: %w", assert.AnError),
		},
		// an id the organisation owns nothing for comes back as a
		// failure rather than as a zero data source.
		"Unknown data source": {
			ID:  xid.New(),
			Err: _errUnknownDataSource,
		},
		"Successful fetch": {
			ID: _testDataSourceID,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			d := dataSourceDeps(t, nil)
			if c.DB != nil {
				d.db = c.DB
			}

			ds, err := d.newInput(t.Context(), NameQueryDataSource).FetchDataSource(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, d.db.(*DBMock).FetchDataSourceCalls(), 1)

			if err != nil {
				return
			}

			require.NotNil(t, ds)
			assert.Equal(t, "prod", ds.Name)
		})
	}
}

func Test_input_FetchDataSources(t *testing.T) {
	t.Parallel()

	d := dataSourceDeps(t, nil)

	got, err := d.newInput(t.Context(), NameListDataSources).FetchDataSources()
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "prod", got[0].Name)
	assert.Len(t, d.db.(*DBMock).FetchDataSourcesCalls(), 1)
}

func Test_input_CheckDataSources(t *testing.T) {
	t.Parallel()

	metric := func(id string) document.Block {
		return document.Block{Type: document.BlockNodeMetricBlock, Attrs: document.Attributes{document.AttrDataSourceID: id}}
	}

	grid := func(blocks ...document.Block) []document.Block {
		return []document.Block{{Type: document.BlockNodeMetricGrid, Content: blocks}}
	}

	unknown := xid.New().String()

	cc := map[string]struct {
		Blocks  []document.Block
		Fetches int
		Err     error
	}{
		"No blocks": {},
		"Owned data source nested in a grid": {
			Blocks:  grid(metric(_testDataSourceID.String())),
			Fetches: 1,
		},
		"Empty id is skipped": {
			Blocks: grid(metric("")),
		},
		"Id that is not an xid": {
			Blocks:  grid(metric(_testDataSourceID.String()), metric("wibble")),
			Fetches: 1,
			Err:     assert.AnError,
		},
		"Id the organisation owns nothing for": {
			Blocks:  grid(metric(_testDataSourceID.String()), metric(unknown)),
			Fetches: 2,
			Err:     fmt.Errorf("metric block dataSourceId %q: %w", unknown, _errUnknownDataSource),
		},
		"Log block naming a data source the organisation does not own": {
			Blocks:  grid(document.Block{Type: document.BlockNodeLogBlock, Attrs: document.Attributes{document.AttrDataSourceID: unknown}}),
			Fetches: 1,
			Err:     fmt.Errorf("log block dataSourceId %q: %w", unknown, _errUnknownDataSource),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			d := dataSourceDeps(t, nil)
			inp := d.newInput(t.Context(), NameInsertBlocks)

			testutil.AssertEqualError(t, c.Err, inp.CheckDataSources(c.Blocks))

			assert.Len(t, d.db.(*DBMock).FetchDataSourceCalls(), c.Fetches)
		})
	}
}

func Test_input_DataSourceRunner(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		ID      xid.ID
		Runners int
		Err     error
	}{
		// an id the organisation owns nothing for is as absent as one that
		// names nothing at all, and says so in terms the model can act on.
		"Unknown data source": {
			ID:  xid.New(),
			Err: _errUnknownDataSource,
		},
		"Successful lookup": {
			ID:      _testDataSourceID,
			Runners: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			runner := &datasourceMock.Runner{}
			d := dataSourceDeps(t, runner)

			got, err := d.newInput(t.Context(), NameQueryDataSource).DataSourceRunner(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, d.db.(*DBMock).FetchDataSourceCalls(), 1)
			assert.Len(t, d.runners.(*DataSourceRunnersMock).RunnerCalls(), c.Runners)

			if err != nil {
				assert.Contains(t, err.Error(), "list_data_sources")
				return
			}

			assert.Same(t, runner, got)
		})
	}
}

func Test_input_FetchDocument(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB       *DBMock
		Role     access.Role
		RulesErr error
		ID       xid.ID
		Fetches  int
		Lookups  int
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			DB:       stubDocumentDB(),
			RulesErr: assert.AnError,
			ID:       _testDocID,
			Err:      assert.AnError,
		},
		"Hidden document is unknown": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},
			},
			Role:    access.RoleHidden,
			ID:      _testDocID,
			Lookups: 1,
			Err:     ErrUnknownDocument,
		},
		"Branch id passed as document id": {
			Role: access.RoleViewer,
			DB: func() *DBMock {
				db := stubDocumentDB()
				db.FetchDocumentFunc = func(context.Context, xid.ID, string, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				}

				return db
			}(),
			ID:      _stubBranchID,
			Lookups: 1,
			Err:     branchAsDocumentError{branch: stubBranchDocument(_testDocID, "org", _stubBranchID, _stubBranchName)},
			Fetches: 1,
		},
		"Error returned by db.FetchDocument": {
			Role:    access.RoleViewer,
			ID:      _testDocID,
			DB:      failingDocumentDB(),
			Err:     assert.AnError,
			Fetches: 1,
		},
		"Unknown document": {
			Role: access.RoleViewer,
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},

				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},
			},
			ID:      _testDocID,
			Lookups: 1,
			Err:     ErrUnknownDocument,
			Fetches: 1,
		},
		"Error returned by db.FetchDocumentByBranchID": {
			Role: access.RoleViewer,
			DB: &DBMock{
				FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},

				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, assert.AnError
				},
			},
			ID:      _testDocID,
			Lookups: 1,
			Err:     fmt.Errorf("fetching branch: %w", assert.AnError),
			Fetches: 1,
		},
		"Default branch": {Role: access.RoleViewer, DB: stubDocumentDB(), ID: _testDocID, Fetches: 1},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.FetchDocumentRulesFunc = stubRules(c.Role, c.RulesErr)

			d := testDeps(c.DB, nil, nil)

			doc, err := d.newInput(t.Context(), NameGetDocument).FetchDocument(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentCalls(), c.Fetches)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.Lookups)

			if err != nil {
				return
			}

			assert.Equal(t, document.DefaultBranch, doc.BranchName)
			assert.True(t, doc.Default)
		})
	}
}

func Test_input_AllowsDocumentRole(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role     access.Role
		RulesErr error
		Lookups  int
		Err      error
	}{
		// a failed lookup is not kept, so the next check tries again.
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Lookups:  2,
			Err:      assert.AnError,
		},
		"Hidden document is unknown": {
			Role:    access.RoleHidden,
			Lookups: 1,
			Err:     ErrUnknownDocument,
		},
		"Role too low names the one needed": {
			Role:    access.RoleViewer,
			Lookups: 1,
			Err:     fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Allowed": {
			Role:    access.RoleEditor,
			Lookups: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchDocumentRulesFunc: stubRules(c.Role, c.RulesErr),
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},
			}

			d := testDeps(db, nil, nil)
			inp := d.newInput(t.Context(), NameReplaceBlocks)

			err := inp.AllowsDocumentRole(_testDocID, access.RoleEditor)
			testutil.AssertEqualError(t, c.Err, err)

			// the steps of one call share the lookup.
			err = inp.AllowsDocumentRole(_testDocID, access.RoleEditor)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, c.Lookups)
			assertMemberRead(t, db.FetchOrganizationMemberRoleCalls())
			assert.Equal(t, "org", calls[0].OrganizationID)
			assert.Equal(t, _testDocID, calls[0].DocumentID)
		})
	}
}

func Test_input_AllowsDocumentCreating(t *testing.T) {
	t.Parallel()

	parentID := xid.New()

	cc := map[string]struct {
		Role     access.Role
		RulesErr error
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Unknown or hidden parent": {
			Role: access.RoleHidden,
			Err:  fmt.Errorf("parent %s: %w", parentID, _errUnknownParent),
		},
		"Viewer of the parent is refused": {
			Role: access.RoleViewer,
			Err: fmt.Errorf(
				"adding a document under %s needs the editor role on it: %w; ask one of its admins for it",
				parentID,
				access.ErrInsufficientRole,
			),
		},
		"Allowed": {Role: access.RoleEditor},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{FetchDocumentRulesFunc: stubRules(c.Role, c.RulesErr)}
			d := testDeps(db, nil, nil)
			err := d.newInput(t.Context(), NameCreateDocument).AllowsDocumentCreating(parentID)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, 1)
			assertMemberRead(t, db.FetchOrganizationMemberRoleCalls())
			assert.Equal(t, "org", calls[0].OrganizationID)
			assert.Equal(t, parentID, calls[0].DocumentID)
		})
	}
}

func Test_input_AllowsDocumentMoving(t *testing.T) {
	t.Parallel()

	from := null.ValueFrom(xid.New())
	to := null.ValueFrom(xid.New())

	cc := map[string]struct {
		BeginErr error
		Role     access.Role
		Checks   int
		Err      error
	}{
		"Error returned by db.BeginTx": {
			BeginErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Refused move says what the user needs": {
			Role:   access.RoleEditor,
			Checks: 1,
			Err: fmt.Errorf(
				"moving a document needs the admin role on it and the editor role on its new parent: %w; ask their admins for them",
				access.ErrInsufficientRole,
			),
		},
		"Allowed": {
			Role:   access.RoleAdmin,
			Checks: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{FetchDocumentRulesFunc: stubRules(c.Role, nil)}
			db := &DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, c.BeginErr)}

			d := testDeps(db, nil, nil)
			err := d.newInput(t.Context(), NameUpdateDocument).AllowsDocumentMoving(&document.Document{ID: _testDocID, ParentID: from}, to)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, tx.LockOrganizationCalls(), c.Checks)

			// the check changes nothing, so its transaction never commits.
			assert.Len(t, tx.RollbackCalls(), c.Checks)
			assert.Empty(t, tx.CommitCalls())
		})
	}
}

func Test_input_checkMoving(t *testing.T) {
	t.Parallel()

	from := null.ValueFrom(xid.New())
	to := null.ValueFrom(xid.New())

	cc := map[string]struct {
		To       null.Value[xid.ID]
		Role     access.Role
		RulesErr error
		Err      error
	}{
		"No error": {
			To:   to,
			Role: access.RoleAdmin,
		},
		"Unexpected error is kept": {
			To:       to,
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		// either document can be the one that is gone.
		"Missing document under a new parent names both": {
			To:       to,
			RulesErr: sql.ErrNoRows,
			Err:      fmt.Errorf("document %s or new parent %s: %w", _testDocID, to.V, ErrUnknownDocument),
		},
		"Missing document moved to the top level": {
			RulesErr: sql.ErrNoRows,
			Err:      ErrUnknownDocument,
		},
		"Missing document under the same parent": {
			To:       from,
			RulesErr: sql.ErrNoRows,
			Err:      ErrUnknownDocument,
		},
		"Role too low for a new parent names both needed": {
			To:   to,
			Role: access.RoleEditor,
			Err: fmt.Errorf(
				"moving a document needs the admin role on it and the editor role on its new parent: %w; ask their admins for them",
				access.ErrInsufficientRole,
			),
		},
		// the top level has no parent to edit.
		"Role too low for the top level names only the admin role": {
			Role: access.RoleEditor,
			Err: fmt.Errorf(
				"moving a document to the top level needs the admin role on it: %w; ask one of its admins for it",
				access.ErrInsufficientRole,
			),
		},
		// under the same parent the move only reorders, so the editor role
		// is enough.
		"Role too low under the same parent names the editor role": {
			To:   from,
			Role: access.RoleViewer,
			Err: fmt.Errorf(
				"document %s needs the editor role: %w; ask one of its admins for it",
				_testDocID,
				access.ErrInsufficientRole,
			),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{FetchDocumentRulesFunc: stubRules(c.Role, c.RulesErr)}

			d := testDeps(nil, nil, nil)
			err := d.newInput(t.Context(), NameUpdateDocument).checkMoving(tx, &document.Document{ID: _testDocID, ParentID: from}, c.To)
			testutil.AssertEqualError(t, c.Err, err)

			assertMemberRead(t, tx.FetchOrganizationMemberRoleCalls())

			calls := tx.FetchDocumentRulesCalls()
			require.NotEmpty(t, calls)

			// the document's own rules are checked first, then the ones of
			// a new parent.
			for i, call := range calls {
				assert.Equal(t, "org", call.OrganizationID)
				assert.Equal(t, []xid.ID{_testDocID, to.V}[i], call.DocumentID)
			}
		})
	}
}

func Test_input_AllowsDocumentDeleting(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		BeginErr error
		Role     access.Role
		Checks   int
		Err      error
	}{
		"Error returned by db.BeginTx": {
			BeginErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Refused delete says who can make it": {
			Role:   access.RoleViewer,
			Checks: 1,
			Err:    fmt.Errorf("%w; ask one of them or an owner to delete it", access.ErrRestrictedSubtree),
		},
		"Allowed": {
			Role:   access.RoleAdmin,
			Checks: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				FetchSubtreeAccessFunc: func(context.Context, xid.ID, string) (access.Subtree, error) {
					return access.Subtree{Rules: []access.Rules{{Everyone: c.Role}}}, nil
				},
			}
			db := &DBMock{BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, c.BeginErr)}

			d := testDeps(db, nil, nil)
			err := d.newInput(t.Context(), NameDeleteDocument).AllowsDocumentDeleting(_testDocID)
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, tx.LockOrganizationCalls(), c.Checks)

			// the check changes nothing, so its transaction never commits.
			assert.Len(t, tx.RollbackCalls(), c.Checks)
			assert.Empty(t, tx.CommitCalls())
		})
	}
}

func Test_input_checkDeleting(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role       access.Role
		SubtreeErr error
		Err        error
	}{
		"No error": {
			Role: access.RoleAdmin,
		},
		"Unexpected error is kept": {
			SubtreeErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Document that is gone": {
			SubtreeErr: sql.ErrNoRows,
			Err:        ErrUnknownDocument,
		},
		"Restricted subtree names who may delete it": {
			Role: access.RoleViewer,
			Err:  fmt.Errorf("%w; ask one of them or an owner to delete it", access.ErrRestrictedSubtree),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tx := &TxMock{
				FetchSubtreeAccessFunc: func(context.Context, xid.ID, string) (access.Subtree, error) {
					return access.Subtree{Rules: []access.Rules{{Everyone: c.Role}}}, c.SubtreeErr
				},
			}

			d := testDeps(nil, nil, nil)
			err := d.newInput(t.Context(), NameDeleteDocument).checkDeleting(tx, _testDocID)
			testutil.AssertEqualError(t, c.Err, err)

			assertMemberRead(t, tx.FetchOrganizationMemberRoleCalls())

			calls := tx.FetchSubtreeAccessCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, _testDocID, calls[0].DocumentID)
			assert.Equal(t, "org", calls[0].OrganizationID)
		})
	}
}

func Test_input_AllowsResourceManaging(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Manager    bool
		ManagerErr error
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Member who manages nothing is refused": {
			Err: fmt.Errorf("tags: %w; ask an owner to make you one of their managers", access.ErrForbiddenResource),
		},
		"Allowed": {Manager: true},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				CanManageResourceFunc: func(context.Context, access.Resource, string, string) (bool, error) {
					return c.Manager, c.ManagerErr
				},
			}

			d := testDeps(db, nil, nil)
			err := d.newInput(t.Context(), NameCreateTag).AllowsResourceManaging(access.ResourceTags)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceTags)
		})
	}
}

func Test_input_unknownDocumentError(t *testing.T) {
	t.Parallel()

	branchDoc := stubBranchDocument(_testDocID, "org", _stubBranchID, _stubBranchName)

	cc := map[string]struct {
		BranchErr  error
		Role       access.Role
		RulesErr   error
		RulesCalls int
		Err        error
	}{
		"Error returned by db.FetchDocumentByBranchID": {
			BranchErr: assert.AnError,
			Err:       fmt.Errorf("fetching branch: %w", assert.AnError),
		},
		"Id names nothing": {
			BranchErr: errutil.ErrNotFound,
			Err:       ErrUnknownDocument,
		},
		"Error returned by DB.FetchDocumentRules": {
			RulesErr:   assert.AnError,
			RulesCalls: 1,
			Err:        assert.AnError,
		},
		// a hidden document's branch must not reveal the document.
		"Branch of a hidden document": {
			Role:       access.RoleHidden,
			RulesCalls: 1,
			Err:        ErrUnknownDocument,
		},
		"Branch of a document the user can view": {
			Role:       access.RoleViewer,
			RulesCalls: 1,
			Err:        branchAsDocumentError{branch: branchDoc},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchDocumentRulesFunc: stubRules(c.Role, c.RulesErr),
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					if c.BranchErr != nil {
						return nil, c.BranchErr
					}

					return stubBranchDocument(_testDocID, "org", _stubBranchID, _stubBranchName), nil
				},
			}

			d := testDeps(db, nil, nil)
			err := d.newInput(t.Context(), NameGetDocument).unknownDocumentError(_stubBranchID)
			testutil.AssertEqualError(t, c.Err, err)

			ff := db.FetchDocumentByBranchIDCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _stubBranchID, ff[0].BranchID)
			assert.Equal(t, "org", ff[0].OrganizationID)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, c.RulesCalls)

			for _, call := range calls {
				assert.Equal(t, _testDocID, call.DocumentID)
			}
		})
	}
}

func Test_input_FetchBranch(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB       *DBMock
		Role     access.Role
		RulesErr error
		Branch   xid.ID
		Result   string
		Listings int
		Lookups  int
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			DB:       stubDocumentDB(),
			RulesErr: assert.AnError,
			Branch:   _stubBranchID,
			Err:      assert.AnError,
		},
		"Branch of a hidden document is unknown": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},
			},
			Role:    access.RoleHidden,
			Branch:  _stubBranchID,
			Lookups: 1,
			Err:     ErrUnknownDocument,
		},
		"Error returned by db.FetchDocumentByBranchID": {
			Role: access.RoleViewer,
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, assert.AnError
				},
			},
			Branch:  _stubBranchID,
			Lookups: 1,
			Err:     assert.AnError,
		},
		"Unknown branch names the ones that exist": {
			Role:     access.RoleViewer,
			DB:       stubDocumentDB(),
			Branch:   _unknownBranchID,
			Listings: 1,
			Lookups:  1,
			Err:      fmt.Errorf("branch %s: %w; the branches are main (%s), draft (%s)", _unknownBranchID, ErrUnknownBranch, _stubMainBranchID, _stubBranchID),
		},
		"Unknown branch of an unknown document": {
			Role: access.RoleViewer,
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},
			},
			Branch:   _unknownBranchID,
			Listings: 1,
			Lookups:  2,
			Err:      ErrUnknownDocument,
		},
		// a branch id resolves on its own, so another document's branch
		// is refused as unknown to this one.
		"Branch of another document": {
			Role: access.RoleViewer,
			DB: func() *DBMock {
				db := stubDocumentDB()
				db.FetchDocumentByBranchIDFunc = func(_ context.Context, branchID xid.ID, orgID string) (*document.Document, error) {
					return stubBranchDocument(xid.New(), orgID, branchID, _stubBranchName), nil
				}

				return db
			}(),
			Branch:   _stubBranchID,
			Listings: 1,
			Lookups:  1,
			Err:      fmt.Errorf("branch %s: %w; the branches are main (%s), draft (%s)", _stubBranchID, ErrUnknownBranch, _stubMainBranchID, _stubBranchID),
		},
		"Default branch": {
			Role:    access.RoleViewer,
			DB:      stubDocumentDB(),
			Branch:  _stubMainBranchID,
			Lookups: 1,
			Result:  document.DefaultBranch,
		},
		"Another branch": {
			Role:    access.RoleViewer,
			DB:      stubDocumentDB(),
			Branch:  _stubBranchID,
			Lookups: 1,
			Result:  _stubBranchName,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.FetchDocumentRulesFunc = stubRules(c.Role, c.RulesErr)

			d := testDeps(c.DB, nil, nil)
			inp := d.newInput(t.Context(), NameGetDocument)

			doc, err := inp.FetchBranch(_testDocID, c.Branch)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.Lookups)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.Listings)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, doc.BranchName)
			assert.Equal(t, c.Branch, doc.BranchID)

			// the steps of one call share the fetch, and asking for the
			// branch as another document's is still refused.
			again, err := inp.FetchBranch(_testDocID, c.Branch)
			require.NoError(t, err)
			assert.Same(t, doc, again)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.Lookups)

			checks := c.DB.FetchDocumentRulesCalls()
			require.Len(t, checks, 1)
			assert.Equal(t, _testDocID, checks[0].DocumentID)

			_, err = inp.FetchBranch(xid.New(), c.Branch)
			require.Error(t, err)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), 2)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), 1)
		})
	}
}

func Test_branchAsDocumentError_Error(t *testing.T) {
	t.Parallel()

	err := branchAsDocumentError{branch: stubBranchDocument(_testDocID, "org", _stubBranchID, _stubBranchName)}
	assert.Equal(
		t,
		fmt.Sprintf("id %s is a branch of document %s (%q); pass %s as document_id and %s as branch_id", _stubBranchID, _testDocID, _stubDocumentName, _testDocID, _stubBranchID),
		err.Error(),
	)
	assert.ErrorIs(t, err, ErrUnknownDocument)
}

func Test_input_unknownBranchError(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB  *DBMock
		Err error
	}{
		// the listing itself failing is passed on.
		"Error returned by db.FetchDocumentBranches": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]document.BranchSummary, error) {
					return nil, assert.AnError
				},
			},
			Err: assert.AnError,
		},
		// the branches the document does have travel with the refusal.
		"Unknown branch names the ones that exist": {
			DB:  stubDocumentDB(),
			Err: fmt.Errorf("branch %s: %w; the branches are main (%s), draft (%s)", _unknownBranchID, ErrUnknownBranch, _stubMainBranchID, _stubBranchID),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := testDeps(c.DB, nil, nil).newInput(t.Context(), NameGetDocument).unknownBranchError(_testDocID, _unknownBranchID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), 1)
		})
	}
}

func Test_input_FetchDocumentBranches(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB      *DBMock
		Result  []document.BranchSummary
		Lookups int
		Err     error
	}{
		"Error returned by db.FetchDocumentBranches": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]document.BranchSummary, error) {
					return nil, assert.AnError
				},
			},
			Err: assert.AnError,
		},
		// every document has a branch, so none means no document.
		"No branches is an unknown document": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, errutil.ErrNotFound
				},
			},
			Lookups: 1,
			Err:     ErrUnknownDocument,
		},
		"Branches listed": {
			DB: stubDocumentDB(),
			Result: []document.BranchSummary{
				{BranchID: _stubMainBranchID, BranchName: document.DefaultBranch, Default: true},
				{BranchID: _stubBranchID, BranchName: _stubBranchName},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := testDeps(c.DB, nil, nil).newInput(t.Context(), NameGetDocument).FetchDocumentBranches(_testDocID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), 1)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), c.Lookups)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_input_UpsertBase(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		SetErr error
		Err    error
	}{
		"Error returned by BaseStore.Set": {SetErr: assert.AnError, Err: assert.AnError},
		"Base stored":                     {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			bases := &BaseStoreMock{
				SetFunc: func(context.Context, string, document.RootBlock) error { return c.SetErr },
			}

			d := testDeps(nil, nil, nil)
			d.bases = bases

			err := d.newInput(t.Context(), NameGetDocument).UpsertBase(_stubMainBranchID, stubContentRoot())
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, bases.SetCalls(), 1)
			assert.Equal(t, "mcp/user/client/"+_stubMainBranchID.String(), bases.SetCalls()[0].Key)
			assert.Equal(t, stubContentRoot(), bases.SetCalls()[0].Content)
		})
	}
}

func Test_input_FetchLiveBranch(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		FlushErr error
		Lookups  int
		Err      error
	}{
		"Error returned by EditApplier.Flush": {FlushErr: assert.AnError, Lookups: 1, Err: assert.AnError},
		// the branch the call already read is read again once flushed.
		"Branch read again after the flush": {Lookups: 2},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubDocumentDB()
			applier := &EditApplierMock{
				FlushFunc: func(context.Context, xid.ID, xid.ID) error { return c.FlushErr },
			}
			inp := testDeps(db, applier, nil).newInput(t.Context(), NameReplaceBlocks)

			_, err := inp.FetchBranch(_testDocID, _stubMainBranchID)
			require.NoError(t, err)

			doc, err := inp.FetchLiveBranch(_testDocID, _stubMainBranchID)
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, applier.FlushCalls(), 1)
			assert.Equal(t, _testDocID, applier.FlushCalls()[0].DocumentID)
			assert.Equal(t, _stubMainBranchID, applier.FlushCalls()[0].BranchID)
			assert.Len(t, db.FetchDocumentByBranchIDCalls(), c.Lookups)

			if err != nil {
				return
			}

			assert.Equal(t, _testDocID, doc.ID)
		})
	}
}

func Test_input_UpsertBaseBlock(t *testing.T) {
	t.Parallel()

	// fresh is the callout's paragraph as read now. base is what the
	// caller read before, with older text in the first paragraph.
	fresh := document.Block{
		Type:    document.BlockNodeParagraph,
		Attrs:   document.Attributes{document.AttrUID: "cp"},
		Content: []document.Block{{Type: document.BlockNodeText, Text: "now"}},
	}
	base := stubContentRoot()
	base.Content[0].Content[0].Text = "before"

	replaced := stubContentRoot()
	replaced.Content[0].Content[0].Text = "before"
	replaced.Content[1].Content[0] = fresh

	other := document.Block{Type: document.BlockNodeParagraph, Attrs: document.Attributes{document.AttrUID: "n"}}

	// inner is a base that read the callout's paragraph alone.
	inner := document.RootBlock{Content: []document.Block{base.Content[0], fresh}}
	callout := stubContentRoot().Content[1]
	bare := document.Block{Type: document.BlockNodeHorizontalRule}

	cc := map[string]struct {
		Base   *document.RootBlock
		GetErr error
		SetErr error
		Block  document.Block
		Result document.RootBlock
		Sets   int
		Err    error
	}{
		"Error returned by BaseStore.Get": {GetErr: assert.AnError, Block: fresh, Err: assert.AnError},
		"No base": {
			GetErr: errutil.ErrNotFound,
			Block:  fresh,
			Result: document.RootBlock{Type: document.BlockNodeDoc, Content: []document.Block{fresh}},
			Sets:   1,
		},
		"Block replaced and the rest kept": {Base: &base, Block: fresh, Result: replaced, Sets: 1},
		"Block the base lacks added at its end": {
			Base:   &base,
			Block:  other,
			Result: document.RootBlock{Content: append(slices.Clone(base.Content), other)},
			Sets:   1,
		},
		"Block holding a block the base read alone replaces that copy": {
			Base:   &inner,
			Block:  callout,
			Result: document.RootBlock{Content: []document.Block{base.Content[0], callout}},
			Sets:   1,
		},
		"Block without an id added at its end": {
			Base:   &base,
			Block:  bare,
			Result: document.RootBlock{Content: append(slices.Clone(base.Content), bare)},
			Sets:   1,
		},
		"Error returned by BaseStore.Set": {Base: &base, SetErr: assert.AnError, Block: fresh, Sets: 1, Err: assert.AnError},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			bases := &BaseStoreMock{
				GetFunc: func(context.Context, string) (*document.RootBlock, error) {
					if c.Base == nil {
						return nil, c.GetErr
					}

					content := *c.Base

					return &content, nil
				},
				SetFunc: func(context.Context, string, document.RootBlock) error { return c.SetErr },
			}

			d := testDeps(nil, nil, nil)
			d.bases = bases

			err := d.newInput(t.Context(), NameGetDocument).UpsertBaseBlock(_stubMainBranchID, c.Block)
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, bases.SetCalls(), c.Sets)

			if err != nil {
				return
			}

			assert.Equal(t, "mcp/user/client/"+_stubMainBranchID.String(), bases.SetCalls()[0].Key)
			assert.Equal(t, c.Result, bases.SetCalls()[0].Content)
		})
	}
}

func Test_input_FetchBaseBlock(t *testing.T) {
	t.Parallel()

	stored := stubContentRoot().Content[0]

	// base holds the paragraph with older text. other holds the callout
	// under the paragraph's uid, as if the block changed type.
	base := stubContentRoot()
	base.Content[0].Content[0].Text = "before"

	other := stubContentRoot()
	other.Content[0] = other.Content[1]
	other.Content[0].Attrs = document.Attributes{document.AttrUID: _stubContentUID}

	cc := map[string]struct {
		Base   *document.RootBlock
		GetErr error
		Result document.Block
		Err    error
	}{
		"Error returned by BaseStore.Get": {GetErr: assert.AnError, Err: assert.AnError},
		"No base":                         {GetErr: errutil.ErrNotFound, Err: _errUnreadBlock},
		"Block not in the base":           {Base: &document.RootBlock{}, Err: _errUnreadBlock},
		"Block of another type":           {Base: &other, Err: _errUnreadBlock},
		"Block as the base holds it":      {Base: &base, Result: base.Content[0]},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			bases := &BaseStoreMock{
				GetFunc: func(context.Context, string) (*document.RootBlock, error) { return c.Base, c.GetErr },
			}

			d := testDeps(nil, nil, nil)
			d.bases = bases

			got, err := d.newInput(t.Context(), NameReplaceBlocks).FetchBaseBlock(_stubMainBranchID, stored)
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, bases.GetCalls(), 1)
			assert.Equal(t, "mcp/user/client/"+_stubMainBranchID.String(), bases.GetCalls()[0].Key)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_input_updateBase(t *testing.T) {
	t.Parallel()

	base := stubContentRoot()
	block, ok := base.FindByUID(_stubContentUID)
	require.True(t, ok)

	block.Content = []document.Block{{Type: document.BlockNodeText, Text: "new"}}
	added := document.Block{Type: document.BlockNodeParagraph, Attrs: document.Attributes{document.AttrUID: "n"}}

	cc := map[string]struct {
		Base   *document.RootBlock
		GetErr error
		SetErr error
		Ops    []edit.Operation
		Result document.RootBlock
		Sets   int
		Err    error
	}{
		"Error returned by BaseStore.Get": {GetErr: assert.AnError, Ops: []edit.Operation{edit.Delete(_stubContentUID)}, Err: assert.AnError},
		"No base":                         {GetErr: errutil.ErrNotFound, Ops: []edit.Operation{edit.Delete(_stubContentUID)}},
		"Error returned by BaseStore.Set": {
			Base: &base, SetErr: assert.AnError, Ops: []edit.Operation{edit.Delete(_stubContentUID)}, Sets: 1, Err: assert.AnError,
		},
		"Op replayed onto the base": {
			Base:   &base,
			Ops:    []edit.Operation{edit.Delete(_stubContentUID)},
			Result: edit.Delete(_stubContentUID).Replay(base),
			Sets:   1,
		},
		"Insert beside a block the base lacks kept at its end": {
			Base:   &base,
			Ops:    []edit.Operation{edit.Insert(edit.PositionAfter, "unread", added)},
			Result: document.RootBlock{Type: base.Type, Content: append(slices.Clone(base.Content), added)},
			Sets:   1,
		},
		"Replace and an insert after it replayed in order": {
			Base:   &base,
			Ops:    []edit.Operation{edit.Replace(_stubContentUID, block, base.Content[0]), edit.Insert(edit.PositionAfter, _stubContentUID, added)},
			Result: document.RootBlock{Type: base.Type, Content: append([]document.Block{block, added}, base.Content[1:]...)},
			Sets:   1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			bases := &BaseStoreMock{
				GetFunc: func(context.Context, string) (*document.RootBlock, error) {
					if c.Base == nil {
						return nil, c.GetErr
					}

					content := *c.Base

					return &content, c.GetErr
				},
				SetFunc: func(context.Context, string, document.RootBlock) error { return c.SetErr },
			}

			d := testDeps(nil, nil, nil)
			d.bases = bases

			err := d.newInput(t.Context(), NameDeleteBlock).updateBase(_stubMainBranchID, c.Ops)
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, bases.SetCalls(), c.Sets)

			if c.Sets == 0 || err != nil {
				return
			}

			assert.Equal(t, "mcp/user/client/"+_stubMainBranchID.String(), bases.SetCalls()[0].Key)
			assert.Equal(t, c.Result, bases.SetCalls()[0].Content)
		})
	}
}

func Test_input_baseKey(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Actor  activity.Actor
		Result string
	}{
		"MCP client": {Actor: activity.MCPActor("user", "client"), Result: "mcp/user/client/"},
		"Other MCP client of the user": {
			Actor:  activity.MCPActor("user", "other"),
			Result: "mcp/user/other/",
		},
		"Assistant": {Actor: activity.AssistantActor("user"), Result: "assistant/user//"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			d := testDeps(nil, nil, nil)
			d.actor = c.Actor

			assert.Equal(t, c.Result+_stubMainBranchID.String(), d.newInput(t.Context(), NameGetDocument).baseKey(_stubMainBranchID))
		})
	}
}

func Test_input_DescendantCount(t *testing.T) {
	t.Parallel()

	nestedID := xid.New()
	tree := document.Summaries{{
		ID: _testDocID,
		Children: document.Summaries{
			{ID: xid.New()},
			{ID: nestedID, Children: document.Summaries{{ID: xid.New()}}},
		},
	}}

	cc := map[string]struct {
		TreeErr error
		ID      xid.ID
		Result  int
		Err     error
	}{
		"Error returned by db.FetchDocumentTree": {
			TreeErr: assert.AnError,
			ID:      _testDocID,
			Err:     assert.AnError,
		},
		"Document at the root counts every level under it": {
			ID:     _testDocID,
			Result: 3,
		},
		"Nested document counts its own subtree": {
			ID:     nestedID,
			Result: 1,
		},
		"Document missing from the tree has none": {
			ID:     xid.New(),
			Result: 0,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchDocumentTreeFunc: func(context.Context, string) (document.Summaries, error) {
					if c.TreeErr != nil {
						return nil, c.TreeErr
					}

					return tree, nil
				},
			}

			d := testDeps(db, nil, nil)
			got, err := d.newInput(t.Context(), NameDeleteDocument).DescendantCount(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			// a delete takes the whole subtree, hidden documents included,
			// so the count reads the tree unfiltered.
			assert.Empty(t, db.FetchAccessIndexCalls())
			require.Len(t, db.FetchDocumentTreeCalls(), 1)
			assert.Equal(t, "org", db.FetchDocumentTreeCalls()[0].OrganizationID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_input_FetchDocumentTree(t *testing.T) {
	t.Parallel()

	placeholderID, visibleID, hiddenID := xid.New(), xid.New(), xid.New()
	tree := document.Summaries{
		{ID: _testDocID, DocumentName: "Shown"},
		{
			ID:              placeholderID,
			DocumentName:    "Placeholder",
			DefaultBranchID: _stubMainBranchID,
			Children:        document.Summaries{{ID: visibleID, DocumentName: "Visible"}},
		},
		{ID: hiddenID, DocumentName: "Hidden"},
	}
	ix := access.Index{
		Parents: map[xid.ID]null.Value[xid.ID]{
			_testDocID:    {},
			placeholderID: {},
			visibleID:     null.ValueFrom(placeholderID),
			hiddenID:      {},
		},
		Rules: map[xid.ID]access.Rules{
			_testDocID:    {Everyone: access.RoleEditor},
			placeholderID: {Everyone: access.RoleHidden},
			visibleID:     {Everyone: access.RoleViewer},
			hiddenID:      {Everyone: access.RoleHidden},
		},
	}

	cc := map[string]struct {
		TreeErr    error
		IndexErr   error
		IndexCalls int
		Result     document.Summaries
		Err        error
	}{
		"Error returned by db.FetchDocumentTree": {
			TreeErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchAccessIndex": {
			IndexErr:   assert.AnError,
			IndexCalls: 1,
			Err:        assert.AnError,
		},
		"Only the documents the user is shown": {
			IndexCalls: 1,
			Result: document.Summaries{
				{ID: _testDocID, DocumentName: "Shown", Role: access.RoleEditor},
				{
					ID:           placeholderID,
					DocumentName: "Placeholder",
					Role:         access.RoleHidden,
					Children:     document.Summaries{{ID: visibleID, DocumentName: "Visible", Role: access.RoleViewer}},
				},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchAccessIndexFunc: stubAccessIndex(ix, c.IndexErr),
				FetchDocumentTreeFunc: func(context.Context, string) (document.Summaries, error) {
					if c.TreeErr != nil {
						return nil, c.TreeErr
					}

					return tree, nil
				},
			}

			d := testDeps(db, nil, nil)
			got, err := d.newInput(t.Context(), NameListDocuments).FetchDocumentTree()
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, db.FetchDocumentTreeCalls(), 1)
			assert.Equal(t, "org", db.FetchDocumentTreeCalls()[0].OrganizationID)

			assertMemberRead(t, db.FetchOrganizationMemberRoleCalls())
			assert.Len(t, db.FetchAccessIndexCalls(), c.IndexCalls)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_input_FetchDocumentRole(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Role access.Role
		Err  error
	}{
		"Error returned by DB.FetchDocumentRules": {
			Err: assert.AnError,
		},
		"Success": {
			Role: access.RoleViewer,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{FetchDocumentRulesFunc: stubRules(c.Role, c.Err)}
			d := testDeps(db, nil, nil)

			inp := d.newInput(t.Context(), NameGetDocument)

			role, err := inp.FetchDocumentRole(_testDocID)
			testutil.AssertEqualError(t, c.Err, err)

			calls := db.FetchDocumentRulesCalls()
			require.Len(t, calls, 1)
			assertMemberRead(t, db.FetchOrganizationMemberRoleCalls())
			assert.Equal(t, "org", calls[0].OrganizationID)
			assert.Equal(t, _testDocID, calls[0].DocumentID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Role, role)

			// the steps of one call share the lookup.
			again, err := inp.FetchDocumentRole(_testDocID)
			require.NoError(t, err)
			assert.Equal(t, c.Role, again)
			assert.Len(t, db.FetchDocumentRulesCalls(), 1)
		})
	}
}

func Test_input_FetchBranchesByDocument(t *testing.T) {
	t.Parallel()

	otherID := xid.New()

	cc := map[string]struct {
		Err    error
		Result map[xid.ID][]document.BranchSummary
	}{
		"Error returned by db.FetchDocumentBranchesByOrganizationID": {
			Err: assert.AnError,
		},
		"Branches keyed by document": {
			Result: map[xid.ID][]document.BranchSummary{
				_testDocID: {
					{BranchID: _stubMainBranchID, DocumentID: _testDocID, Default: true},
					{BranchID: _stubBranchID, DocumentID: _testDocID},
				},
				otherID: {
					{BranchID: _unknownBranchID, DocumentID: otherID, Default: true},
				},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchDocumentBranchesByOrganizationIDFunc: func(context.Context, string) ([]document.BranchSummary, error) {
					if c.Err != nil {
						return nil, c.Err
					}

					return []document.BranchSummary{
						{BranchID: _stubMainBranchID, DocumentID: _testDocID, Default: true},
						{BranchID: _stubBranchID, DocumentID: _testDocID},
						{BranchID: _unknownBranchID, DocumentID: otherID, Default: true},
					}, nil
				},
			}

			got, err := testDeps(db, nil, nil).newInput(t.Context(), NameListDocuments).FetchBranchesByDocument()
			testutil.AssertEqualError(t, c.Err, err)

			require.Len(t, db.FetchDocumentBranchesByOrganizationIDCalls(), 1)
			assert.Equal(t, "org", db.FetchDocumentBranchesByOrganizationIDCalls()[0].OrganizationID)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_input_FetchDocumentChildren(t *testing.T) {
	t.Parallel()

	parentID := null.ValueFrom(_testDocID)
	visibleID, placeholderID, hiddenID := xid.New(), xid.New(), xid.New()
	children := document.Summaries{
		{ID: visibleID, DocumentName: "Visible"},
		{ID: placeholderID, DocumentName: "Placeholder"},
		{ID: hiddenID, DocumentName: "Hidden"},
	}

	cc := map[string]struct {
		Index         access.Index
		IndexErr      error
		ChildrenErr   error
		ChildrenCalls int
		Result        document.Summaries
		Err           error
	}{
		"Error returned by DB.FetchAccessIndex": {
			IndexErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Parent the user is not shown is refused": {
			Index: access.Index{
				Parents: map[xid.ID]null.Value[xid.ID]{visibleID: {}},
				Rules:   map[xid.ID]access.Rules{visibleID: {Everyone: access.RoleViewer}},
			},
			Err: fmt.Errorf("parent %s: %w", _testDocID, ErrUnknownDocument),
		},
		"Error returned by db.FetchDocumentTreeByDocumentParentID": {
			Index: access.Index{
				Parents: map[xid.ID]null.Value[xid.ID]{_testDocID: {}},
				Rules:   map[xid.ID]access.Rules{_testDocID: {Everyone: access.RoleEditor}},
			},
			ChildrenErr:   assert.AnError,
			ChildrenCalls: 1,
			Err:           assert.AnError,
		},
		"Only the children the user is shown": {
			// the placeholder has a child the user can view.
			Index: access.Index{
				Parents: map[xid.ID]null.Value[xid.ID]{
					_testDocID:    {},
					visibleID:     parentID,
					placeholderID: parentID,
					hiddenID:      parentID,
					_nestedDocID:  null.ValueFrom(placeholderID),
				},
				Rules: map[xid.ID]access.Rules{
					_testDocID:   {Everyone: access.RoleHidden},
					visibleID:    {Everyone: access.RoleViewer},
					_nestedDocID: {Everyone: access.RoleViewer},
				},
			},
			ChildrenCalls: 1,
			Result: document.Summaries{
				{ID: visibleID, DocumentName: "Visible", Role: access.RoleViewer},
				{ID: placeholderID, DocumentName: "Placeholder", Role: access.RoleHidden},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchAccessIndexFunc: stubAccessIndex(c.Index, c.IndexErr),
				FetchDocumentTreeByDocumentParentIDFunc: func(context.Context, null.Value[xid.ID], string) (document.Summaries, error) {
					if c.ChildrenErr != nil {
						return nil, c.ChildrenErr
					}

					return children, nil
				},
			}

			d := testDeps(db, nil, nil)
			got, err := d.newInput(t.Context(), NameListDocuments).FetchDocumentChildren(parentID)
			testutil.AssertEqualError(t, c.Err, err)

			assertMemberRead(t, db.FetchOrganizationMemberRoleCalls())
			assert.Len(t, db.FetchAccessIndexCalls(), 1)

			calls := db.FetchDocumentTreeByDocumentParentIDCalls()
			require.Len(t, calls, c.ChildrenCalls)

			for _, call := range calls {
				assert.Equal(t, parentID, call.ParentID)
				assert.Equal(t, "org", call.OrganizationID)
			}

			assert.Empty(t, db.FetchDocumentTreeCalls())

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_input_CreateDocument(t *testing.T) {
	t.Parallel()

	type tcase struct {
		DB       *DBMock
		Tx       *TxMock
		Queue    *SearchQueueMock
		Parent   null.Value[xid.ID]
		Role     access.Role
		RulesErr error
		Allows   int
		Begins   int
		Inserts  int
		Records  int
		Entries  int
		Rules    int
		Commits  int
		Jobs     int
		Notifies int
		Err      error
	}

	stubQueue := func(enqueueErr error) *SearchQueueMock {
		return &SearchQueueMock{
			EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
				return enqueueErr
			},
		}
	}

	stubTx := func(insertErr, recordErr, entryErr, rulesErr, commitErr error) *TxMock {
		return &TxMock{
			InsertDocumentFunc: func(context.Context, document.Document) error {
				return insertErr
			},
			RecordDocumentBranchHistoryEntryFunc: func(context.Context, xid.ID, string, null.String, bool) (xid.ID, error) {
				return xid.ID{}, recordErr
			},
			InsertDocumentActivityEntriesFunc: func(context.Context, ...activity.Entry) error {
				return entryErr
			},
			ReplaceDocumentRulesFunc: func(context.Context, activity.Actor, access.Rules, string) error {
				return rulesErr
			},
			CommitFunc: func() error { return commitErr },
		}
	}

	stubDB := func(tx *TxMock, beginErr error) *DBMock {
		return &DBMock{
			BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, beginErr),
		}
	}

	cc := map[string]tcase{
		"Error returned by DB.FetchDocumentRules": func() tcase {
			// the parent is checked here rather than by the caller, so
			// the invariant travels with the write that depends on it.
			return tcase{DB: stubDB(nil, nil), Queue: stubQueue(nil), Parent: null.ValueFrom(xid.New()), RulesErr: assert.AnError, Allows: 1, Err: assert.AnError}
		}(),
		"Unknown or hidden parent": func() tcase {
			parentID := xid.New()

			return tcase{DB: stubDB(nil, nil), Queue: stubQueue(nil), Parent: null.ValueFrom(parentID), RulesErr: errutil.ErrNotFound, Allows: 1, Err: fmt.Errorf("parent %s: %w", parentID, _errUnknownParent)}
		}(),
		"Error returned by db.BeginTx": func() tcase {
			return tcase{DB: stubDB(nil, assert.AnError), Queue: stubQueue(nil), Begins: 1, Err: assert.AnError}
		}(),
		"Error returned by Tx.InsertDocument": func() tcase {
			tx := stubTx(assert.AnError, nil, nil, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Begins: 1, Inserts: 1, Err: assert.AnError}
		}(),
		"Error returned by Tx.RecordDocumentBranchHistoryEntry": func() tcase {
			tx := stubTx(nil, assert.AnError, nil, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Begins: 1, Inserts: 1, Records: 1, Err: assert.AnError}
		}(),
		"Error returned by Tx.InsertDocumentActivityEntries": func() tcase {
			tx := stubTx(nil, nil, assert.AnError, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Begins: 1, Inserts: 1, Records: 1, Entries: 1, Err: assert.AnError}
		}(),
		"Error returned by Tx.ReplaceDocumentRules": func() tcase {
			tx := stubTx(nil, nil, nil, assert.AnError, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Begins: 1, Inserts: 1, Records: 1, Entries: 1, Rules: 1, Err: assert.AnError}
		}(),
		"Error returned by SearchQueue.Enqueue": func() tcase {
			tx := stubTx(nil, nil, nil, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(assert.AnError), Begins: 1, Inserts: 1, Records: 1, Entries: 1, Rules: 1, Jobs: 1, Err: assert.AnError}
		}(),
		"Error returned by Tx.Commit": func() tcase {
			tx := stubTx(nil, nil, nil, nil, assert.AnError)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Begins: 1, Inserts: 1, Records: 1, Entries: 1, Rules: 1, Commits: 1, Jobs: 1, Err: assert.AnError}
		}(),
		"Every write lands together": func() tcase {
			tx := stubTx(nil, nil, nil, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Begins: 1, Inserts: 1, Records: 1, Entries: 1, Rules: 1, Commits: 1, Jobs: 1, Notifies: 1}
		}(),
		"Nested document inherits its rules": func() tcase {
			tx := stubTx(nil, nil, nil, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Parent: null.ValueFrom(xid.New()), Role: access.RoleEditor, Allows: 1, Begins: 1, Inserts: 1, Records: 1, Entries: 1, Commits: 1, Jobs: 1, Notifies: 1}
		}(),
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tree := &TreeNotifierMock{}
			c.DB.FetchDocumentRulesFunc = stubRules(c.Role, c.RulesErr)

			deps := testDeps(c.DB, nil, tree)
			deps.searchQueue = c.Queue
			inp := deps.newInput(t.Context(), NameCreateDocument)

			doc := document.Document{ID: xid.New(), BranchID: xid.New(), ParentID: c.Parent}

			err := inp.CreateDocument(doc)
			testutil.AssertEqualError(t, c.Err, err)

			allows := c.DB.FetchDocumentRulesCalls()
			require.Len(t, allows, c.Allows)

			for _, call := range allows {
				assert.Equal(t, c.Parent.V, call.DocumentID)
			}

			assert.Len(t, c.DB.BeginTxCalls(), c.Begins)
			assert.Len(t, tree.NotifyTreeChangeCalls(), c.Notifies)

			ff := c.Queue.EnqueueCalls()
			require.Len(t, ff, c.Jobs)

			if c.Jobs != 0 {
				assert.Same(t, c.Tx, ff[0].Tx)
				assert.Equal(t, doc.ID, ff[0].J.DocumentID.V)
				assert.Equal(t, doc.BranchID, ff[0].J.BranchID.V)
			}

			if c.Tx == nil {
				return
			}

			assert.Len(t, c.Tx.InsertDocumentCalls(), c.Inserts)
			rr := c.Tx.ReplaceDocumentRulesCalls()
			require.Len(t, rr, c.Rules)

			if c.Rules != 0 {
				assert.Equal(t, _testActor, rr[0].Actor)
				assert.Equal(t, access.CreatorRules(doc.ID, "user"), rr[0].Rules)
				assert.Equal(t, "org", rr[0].OrganizationID)
			}

			recordCallsList := c.Tx.RecordDocumentBranchHistoryEntryCalls()
			require.Len(t, recordCallsList, c.Records)

			if c.Records != 0 {
				entry := recordCallsList[0]
				assert.Equal(t, "org", entry.OrganizationID)
				assert.Equal(t, null.StringFrom("user"), entry.By)
				assert.Equal(t, doc.BranchID, entry.BranchID)
				assert.True(t, entry.Boundary)
			}

			ee := c.Tx.InsertDocumentActivityEntriesCalls()
			require.Len(t, ee, c.Entries)

			if c.Entries > 0 {
				require.Len(t, ee[0].Entries, 1)
				assert.Equal(t, activity.TypeDocumentCreated, ee[0].Entries[0].Type)
				assert.Equal(t, _testActor, ee[0].Entries[0].Actor)
				assert.Equal(t, doc.ID, ee[0].Entries[0].DocumentID)
				assert.Equal(t, null.ValueFrom(doc.BranchID), ee[0].Entries[0].BranchID)
			}

			assert.Len(t, c.Tx.CommitCalls(), c.Commits)

			// the rollback is deferred unconditionally; after a
			// successful commit it is a harmless no-op.
			assert.Len(t, c.Tx.RollbackCalls(), 1)
		})
	}
}

func Test_input_DeleteDocument(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	parentID := null.ValueFrom(xid.New())

	type tcase struct {
		DB         *DBMock
		Tx         *TxMock
		Role       access.Role
		SubtreeErr error
		Allows     int
		Begins     int
		Queue      *SearchQueueMock
		Commits    int
		Jobs       int
		Err        error
	}

	stubQueue := func(enqueueErr error) *SearchQueueMock {
		return &SearchQueueMock{
			EnqueueFunc: func(context.Context, sqlutil.Tx, search.Job) error {
				return enqueueErr
			},
		}
	}

	stubTx := func(ids []xid.ID, deleteErr, commitErr error) *TxMock {
		return &TxMock{
			DeleteDocumentFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
				return ids, deleteErr
			},
			CommitFunc: func() error { return commitErr },
		}
	}

	stubDB := func(tx *TxMock, beginErr error) *DBMock {
		return &DBMock{
			FetchDocumentFunc: func(context.Context, xid.ID, string, string) (*document.Document, error) {
				return &document.Document{ID: docID, ParentID: parentID}, nil
			},
			BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, beginErr),
		}
	}

	cc := map[string]tcase{
		"Error returned by Tx.FetchSubtreeAccess": func() tcase {
			tx := stubTx(nil, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), SubtreeErr: assert.AnError, Allows: 1, Begins: 1, Err: assert.AnError}
		}(),
		"Delete of a subtree the user may not delete": func() tcase {
			tx := stubTx(nil, nil, nil)

			return tcase{
				DB:     stubDB(tx, nil),
				Tx:     tx,
				Queue:  stubQueue(nil),
				Role:   access.RoleViewer,
				Allows: 1,
				Begins: 1,
				Err:    fmt.Errorf("%w; ask one of them or an owner to delete it", access.ErrRestrictedSubtree),
			}
		}(),
		"Error returned by db.BeginTx": func() tcase {
			return tcase{DB: stubDB(nil, assert.AnError), Queue: stubQueue(nil), Begins: 1, Err: assert.AnError}
		}(),
		"Error returned by Tx.DeleteDocument": func() tcase {
			tx := stubTx(nil, assert.AnError, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Role: access.RoleAdmin, Allows: 1, Begins: 1, Err: assert.AnError}
		}(),
		"Error returned by SearchQueue.Enqueue": func() tcase {
			tx := stubTx([]xid.ID{docID}, nil, nil)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(assert.AnError), Role: access.RoleAdmin, Allows: 1, Begins: 1, Jobs: 1, Err: assert.AnError}
		}(),
		"Error returned by Tx.Commit": func() tcase {
			tx := stubTx([]xid.ID{docID}, nil, assert.AnError)

			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Role: access.RoleAdmin, Allows: 1, Begins: 1, Commits: 1, Jobs: 1, Err: assert.AnError}
		}(),
		"Document deleted while the delete waited": func() tcase {
			tx := stubTx(nil, nil, nil)

			return tcase{
				DB:         stubDB(tx, nil),
				Tx:         tx,
				Queue:      stubQueue(nil),
				SubtreeErr: sql.ErrNoRows,
				Allows:     1,
				Begins:     1,
				Err:        ErrUnknownDocument,
			}
		}(),
		"Delete and search removal land together": func() tcase {
			tx := stubTx([]xid.ID{docID, xid.New()}, nil, nil)

			// one job per cascade-deleted document.
			return tcase{DB: stubDB(tx, nil), Tx: tx, Queue: stubQueue(nil), Role: access.RoleAdmin, Allows: 1, Begins: 1, Commits: 1, Jobs: 2}
		}(),
		"Error returned by db.FetchDocument": func() tcase {
			return tcase{DB: failingDocumentDB(), Queue: stubQueue(nil), Err: assert.AnError}
		}(),
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tree := &TreeNotifierMock{}

			if c.Tx != nil {
				c.Tx.FetchSubtreeAccessFunc = func(context.Context, xid.ID, string) (access.Subtree, error) {
					return access.Subtree{Rules: []access.Rules{{Everyone: c.Role}}}, c.SubtreeErr
				}
			}

			deps := testDeps(c.DB, nil, tree)
			deps.searchQueue = c.Queue
			inp := deps.newInput(t.Context(), NameDeleteDocument)

			err := inp.DeleteDocument(docID)
			testutil.AssertEqualError(t, c.Err, err)

			// only a committed delete changes the tree.
			if err != nil {
				assert.Empty(t, tree.NotifyTreeChangeCalls())
			} else {
				require.Len(t, tree.NotifyTreeChangeCalls(), 1)
				assert.Equal(t, "org", tree.NotifyTreeChangeCalls()[0].OrganizationID)
			}

			assert.Len(t, c.DB.FetchDocumentCalls(), 1)
			assert.Len(t, c.DB.BeginTxCalls(), c.Begins)

			ff := c.Queue.EnqueueCalls()
			require.Len(t, ff, c.Jobs)

			if c.Jobs != 0 {
				assert.Same(t, c.Tx, ff[0].Tx)
				assert.True(t, ff[0].J.DocumentID.Valid)
				assert.False(t, ff[0].J.BranchID.Valid)
			}

			if c.Tx == nil {
				return
			}

			assertMemberRead(t, c.Tx.FetchOrganizationMemberRoleCalls())
			assert.Len(t, c.Tx.LockOrganizationCalls(), c.Allows)

			subtrees := c.Tx.FetchSubtreeAccessCalls()
			require.Len(t, subtrees, c.Allows)

			for _, call := range subtrees {
				assert.Equal(t, docID, call.DocumentID)
				assert.Equal(t, "org", call.OrganizationID)
			}

			// a refused delete writes nothing.
			if c.SubtreeErr != nil || c.Role == access.RoleViewer {
				assert.Empty(t, c.Tx.DeleteDocumentCalls())
			} else {
				assert.Len(t, c.Tx.DeleteDocumentCalls(), 1)
			}

			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Len(t, c.Tx.RollbackCalls(), 1)
		})
	}
}

func Test_input_MoveDocument(t *testing.T) {
	t.Parallel()

	docID := xid.New()
	branchID := xid.New()
	parentID := null.ValueFrom(xid.New())
	inheritingIDs := []xid.ID{docID, xid.New()}

	moveTx := func(updateErr, commitErr error) *TxMock {
		return &TxMock{
			UpdateDocumentParentIDFunc: func(context.Context, activity.Actor, xid.ID, null.Value[xid.ID], null.Value[xid.ID], string) error {
				return updateErr
			},
			CommitFunc: func() error { return commitErr },
		}
	}

	moveDB := func(tx *TxMock, beginErr error) *DBMock {
		return &DBMock{
			BeginTxFunc: testutil.StubBeginTx[sqlutil.Tx](tx, beginErr),
			FetchInheritingDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
				return inheritingIDs, nil
			},
		}
	}

	cc := map[string]struct {
		Tx       *TxMock
		BeginErr error
		Role     access.Role
		RulesErr error
		Parent   null.Value[xid.ID]
		Allows   int
		Updates  int
		Commits  int
		Notifies int
		Moves    int
		TagTrees int
		Resets   int
		Err      error
	}{
		"Error returned by db.BeginTx": {
			Tx:       moveTx(nil, nil),
			BeginErr: assert.AnError,
			Parent:   parentID,
			Err:      assert.AnError,
		},
		"Error returned by Tx.FetchDocumentRules": {
			Tx:       moveTx(nil, nil),
			Allows:   1,
			RulesErr: assert.AnError,
			Parent:   parentID,
			Err:      assert.AnError,
		},
		"Document or parent that is gone": {
			Tx:       moveTx(nil, nil),
			Allows:   1,
			RulesErr: errutil.ErrNotFound,
			Parent:   parentID,
			Err:      fmt.Errorf("document %s or new parent %s: %w", docID, parentID.V, ErrUnknownDocument),
		},
		"Move the user may not make": {
			Tx:     moveTx(nil, nil),
			Allows: 1,
			Role:   access.RoleEditor,
			Parent: parentID,
			Err: fmt.Errorf(
				"moving a document needs the admin role on it and the editor role on its new parent: %w; ask their admins for them",
				access.ErrInsufficientRole,
			),
		},
		"A move under its own subtree is refused": {
			Tx:      moveTx(document.ErrInvalidParent, nil),
			Role:    access.RoleAdmin,
			Allows:  1,
			Parent:  parentID,
			Updates: 1,
			Err:     _errCyclicParent,
		},
		"Error returned by Tx.UpdateDocumentParentID": {
			Tx:      moveTx(assert.AnError, nil),
			Role:    access.RoleAdmin,
			Allows:  1,
			Parent:  parentID,
			Updates: 1,
			Err:     assert.AnError,
		},
		"Error returned by Tx.Commit": {
			Tx:      moveTx(nil, assert.AnError),
			Parent:  parentID,
			Role:    access.RoleAdmin,
			Allows:  1,
			Updates: 1,
			Commits: 1,
			Err:     assert.AnError,
		},
		// the old and the new subtree both change shape, and the
		// document may now follow other rules.
		"Moved under a parent": {
			Tx:       moveTx(nil, nil),
			Role:     access.RoleAdmin,
			Allows:   1,
			Commits:  1,
			Parent:   parentID,
			Updates:  1,
			Notifies: 1,
			Moves:    1,
			TagTrees: 1,
			Resets:   1,
		},
		// the document already sat at the root, so one subtree changes
		// and its rules stay.
		"A move to the root has no destination to check": {
			Tx:       moveTx(nil, nil),
			Role:     access.RoleAdmin,
			Allows:   1,
			Commits:  1,
			Updates:  1,
			Notifies: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.Tx.FetchDocumentRulesFunc = stubRules(c.Role, c.RulesErr)

			db := moveDB(c.Tx, c.BeginErr)
			tree := &TreeNotifierMock{}
			documentAccess := &AccessNotifierMock{}
			tags := &TagNotifierMock{}
			realtime := &ConnectionResetterMock{}
			d := testDeps(db, nil, tree)
			d.documentAccess = documentAccess
			d.tags = tags
			d.realtime = realtime
			inp := d.newInput(t.Context(), NameUpdateDocument)
			inp.roles = map[xid.ID]access.Role{docID: access.RoleAdmin}

			err := inp.MoveDocument(&document.Document{ID: docID, BranchID: branchID}, c.Parent)
			testutil.AssertEqualError(t, c.Err, err)

			// a new parent can change the rules the document follows, so
			// a role read before the move is not kept.
			if c.Moves != 0 {
				assert.Empty(t, inp.roles)
			} else {
				assert.Len(t, inp.roles, 1)
			}

			assertMemberRead(t, c.Tx.FetchOrganizationMemberRoleCalls())
			assert.Len(t, c.Tx.LockOrganizationCalls(), c.Allows)

			uu := c.Tx.UpdateDocumentParentIDCalls()
			require.Len(t, uu, c.Updates)

			for _, u := range uu {
				assert.Equal(t, _testActor, u.Actor)
				assert.Equal(t, null.Value[xid.ID]{}, u.FromID)
				assert.Equal(t, c.Parent, u.ToID)
			}

			assert.Len(t, db.BeginTxCalls(), 1)
			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Len(t, c.Tx.RollbackCalls(), c.Allows)
			assert.Len(t, tree.NotifyTreeChangeCalls(), c.Notifies)
			assert.Len(t, tags.NotifyTreeChangeCalls(), c.TagTrees)

			mm := documentAccess.NotifyDocumentAccessChangeCalls()
			require.Len(t, mm, c.Moves)

			for _, m := range mm {
				assert.Equal(t, "org", m.OrganizationID)
				assert.Equal(t, []xid.ID{docID}, m.DocumentIDs)
			}

			assert.Len(t, db.FetchInheritingDocumentIDsCalls(), c.Resets)

			resets := realtime.ResetConnectionsCalls()
			require.Len(t, resets, c.Resets)

			for _, r := range resets {
				assert.Equal(t, inheritingIDs, r.DocumentIDs)
				assert.Empty(t, r.UserIDs)
			}
		})
	}
}

func Test_input_resetConnections(t *testing.T) {
	t.Parallel()

	ids := []xid.ID{_testDocID, xid.New()}

	cc := map[string]struct {
		FetchErr error
		ResetErr error
		Resets   int
		Log      string
	}{
		"Error returned by db.FetchInheritingDocumentIDs": {
			FetchErr: assert.AnError,
			Log:      "cannot fetch the documents whose connections to reset",
		},
		"Error returned by ConnectionResetter.ResetConnections": {
			ResetErr: assert.AnError,
			Resets:   1,
			Log:      "cannot reset document connections",
		},
		"Connections reset": {
			Resets: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchInheritingDocumentIDsFunc: func(context.Context, xid.ID, string) ([]xid.ID, error) {
					return ids, c.FetchErr
				},
			}

			realtime := &ConnectionResetterMock{
				ResetConnectionsFunc: func(context.Context, []xid.ID, []string) error {
					return c.ResetErr
				},
			}

			var buf bytes.Buffer

			d := testDeps(db, nil, nil)
			d.realtime = realtime
			d.log = slog.New(slog.NewTextHandler(&buf, nil))

			ctx, cancel := context.WithCancel(t.Context())
			cancel()

			// the move has landed, so a caller that left does not stop the
			// reset.
			d.newInput(ctx, NameUpdateDocument).resetConnections(_testDocID)

			ff := db.FetchInheritingDocumentIDsCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testDocID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)
			require.NoError(t, ff[0].Ctx.Err())

			rr := realtime.ResetConnectionsCalls()
			require.Len(t, rr, c.Resets)

			for _, r := range rr {
				assert.Equal(t, ids, r.DocumentIDs)
				assert.Empty(t, r.UserIDs)
			}

			if c.Log == "" {
				assert.Empty(t, buf.String())
				return
			}

			assert.Contains(t, buf.String(), c.Log)
		})
	}
}

func Test_input_RenameDocument(t *testing.T) {
	t.Parallel()

	parentID := null.ValueFrom(xid.New())
	doc := &document.Document{ID: _testDocID, BranchID: _stubMainBranchID, ParentID: parentID}

	failing := &EditApplierMock{
		ApplyFunc: func(context.Context, xid.ID, xid.ID, []edit.Operation, activity.Actor, bool) (edit.Result, error) {
			return edit.Result{}, assert.AnError
		},
	}

	cc := map[string]struct {
		Applier *EditApplierMock
		Name    string
		Icon    string
		Ops     int
		Fetches int
		Applies int
		Notify  int
		Err     error
	}{
		"Nothing to change": {Applier: stubApplier()},
		"Error returned by applier.Apply": {
			Applier: failing,
			Name:    "Playbook",
			Fetches: 1,
			Applies: 1,
			Err:     assert.AnError,
		},
		"Renamed": {Applier: stubApplier(), Name: "Playbook", Ops: 1, Fetches: 1, Applies: 1, Notify: 1},
		"Renamed with a new icon": {
			Applier: stubApplier(),
			Name:    "Playbook",
			Icon:    "mingcute:rocket-fill",
			Ops:     2,
			Fetches: 1,
			Applies: 1,
			Notify:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := stubDocumentDB()
			tree := &TreeNotifierMock{}
			inp := testDeps(db, c.Applier, tree).newInput(t.Context(), NameUpdateDocument)

			err := inp.RenameDocument(doc, c.Name, c.Icon)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, db.FetchDocumentByBranchIDCalls(), c.Fetches)
			assert.Empty(t, db.FetchDocumentBranchesCalls())

			calls := c.Applier.ApplyCalls()
			require.Len(t, calls, c.Applies)

			// the document's own row in the tree shows the change.
			ff := tree.NotifyTreeChangeCalls()
			require.Len(t, ff, c.Notify)

			if c.Notify > 0 {
				assert.Equal(t, "org", ff[0].OrganizationID)
			}

			if err != nil || c.Applies == 0 {
				return
			}

			assert.Len(t, calls[0].Ops, c.Ops)
		})
	}
}

func Test_input_Warn(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	d := testDeps(nil, nil, nil)
	d.log = slog.New(slog.NewTextHandler(&buf, nil))

	d.newInput(t.Context(), NameSearchDocuments).Warn("something degraded", slog.String("key", "value"))

	assert.Contains(t, buf.String(), "something degraded")
	assert.Contains(t, buf.String(), "search_documents")
	assert.Contains(t, buf.String(), "value")
}

func Test_input_AllowsBranchWriting(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Protected bool
		Lookups   int
		Err       error
	}{
		"Protected branch": {
			Protected: true,
			Lookups:   1,
			Err:       fmt.Errorf("branch main: %w; write to one of draft (%s)", _errBranchProtected, _stubBranchID),
		},
		"Unprotected branch": {},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := protectedDocumentDB()
			doc := &document.Document{ID: _testDocID, BranchName: document.DefaultBranch, Protected: c.Protected}

			err := testDeps(db, nil, nil).newInput(t.Context(), NameUpdateDocument).AllowsBranchWriting(doc)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, db.FetchDocumentBranchesCalls(), c.Lookups)
		})
	}
}

func Test_input_protectedBranchError(t *testing.T) {
	t.Parallel()

	doc := &document.Document{ID: _testDocID, BranchName: document.DefaultBranch, Protected: true}

	cc := map[string]struct {
		DB  *DBMock
		Err error
	}{
		// a listing that fails still says the branch is protected.
		"Error returned by db.FetchDocumentBranches": {
			DB: &DBMock{
				FetchDocumentBranchesFunc: func(context.Context, xid.ID, string) ([]document.BranchSummary, error) {
					return nil, assert.AnError
				},
			},
			Err: fmt.Errorf("branch main: %w; %w", _errBranchProtected, fmt.Errorf("fetching branches: %w", assert.AnError)),
		},
		"Unprotected branches are offered": {
			DB:  protectedDocumentDB(),
			Err: fmt.Errorf("branch main: %w; write to one of draft (%s)", _errBranchProtected, _stubBranchID),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := testDeps(c.DB, nil, nil).newInput(t.Context(), NameInsertBlocks).protectedBranchError(doc)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), 1)
		})
	}
}

func Test_input_ApplyEdit(t *testing.T) {
	t.Parallel()

	docID := _testDocID

	type tcase struct {
		DB       *DBMock
		Applier  *EditApplierMock
		Branch   xid.ID
		Bases    *BaseStoreMock
		Viewer   bool
		Listings int
		Applies  int

		// Ops is how many operations the batch holds; 0 means one.
		Ops  int
		Sets int
		Log  string
		Err  error
	}

	cc := map[string]tcase{
		"Viewer is refused before anything is applied": {
			DB:      stubDocumentDB(),
			Applier: stubApplier(),
			Viewer:  true,
			Err:     fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Error returned by db.FetchDocumentByBranchID": {
			DB: &DBMock{
				FetchDocumentByBranchIDFunc: func(context.Context, xid.ID, string) (*document.Document, error) {
					return nil, assert.AnError
				},
			},
			Applier: stubApplier(),
			Err:     assert.AnError,
		},
		"Error returned by applier.Apply": {
			DB: stubDocumentDB(),
			Applier: &EditApplierMock{
				ApplyFunc: func(context.Context, xid.ID, xid.ID, []edit.Operation, activity.Actor, bool) (edit.Result, error) {
					return edit.Result{}, assert.AnError
				},
			},
			Applies: 1,
			Err:     assert.AnError,
		},
		"Protected branch is refused before anything is applied": {
			DB:       protectedDocumentDB(),
			Applier:  stubApplier(),
			Listings: 1,
			Err:      fmt.Errorf("branch main: %w; write to one of draft (%s)", _errBranchProtected, _stubBranchID),
		},
		"Protected branch with no alternative says so": func() tcase {
			db := protectedDocumentDB()
			db.FetchDocumentBranchesFunc = stubBranches(true, true)

			return tcase{
				DB:       db,
				Applier:  stubApplier(),
				Listings: 1,
				Err:      fmt.Errorf("branch main: %w; the document has no unprotected branch to write to", _errBranchProtected),
			}
		}(),
		"Applied to a named branch": func() tcase {
			// the branch has to belong to the document being edited.
			db := stubDocumentDB()
			db.FetchDocumentByBranchIDFunc = func(_ context.Context, branchID xid.ID, orgID string) (*document.Document, error) {
				return stubBranchDocument(docID, orgID, branchID, _stubBranchName), nil
			}

			return tcase{
				DB:      db,
				Applier: stubApplier(),
				Branch:  _stubBranchID,
				Applies: 1,
			}
		}(),
		"Nothing applied is a failure rather than a result": {
			DB: stubDocumentDB(),
			Applier: &EditApplierMock{
				ApplyFunc: func(context.Context, xid.ID, xid.ID, []edit.Operation, activity.Actor, bool) (edit.Result, error) {
					return edit.Result{
						Errors: []edit.OpError{{Index: 0, Message: "block_uid not found: a"}},
					}, nil
				},
			},
			Applies: 1,
			Err:     fmt.Errorf("applying edit: %w", errors.New("no block with uid a in this document; call get_document for the current uids")),
		},
		"Failed batch names the operation that failed": {
			DB: stubDocumentDB(),
			Applier: &EditApplierMock{
				ApplyFunc: func(context.Context, xid.ID, xid.ID, []edit.Operation, activity.Actor, bool) (edit.Result, error) {
					return edit.Result{
						Errors: []edit.OpError{{Index: 1, Message: "uid not found"}},
					}, nil
				},
			},
			Ops:     2,
			Applies: 1,
			Err:     fmt.Errorf("applying edit: %w", errors.New("nothing was applied; operation 2: uid not found")),
		},
		"Error returned by BaseStore.Get is logged": {
			DB:      stubDocumentDB(),
			Applier: stubApplier(),
			Bases: &BaseStoreMock{
				GetFunc: func(context.Context, string) (*document.RootBlock, error) { return nil, assert.AnError },
			},
			Applies: 1,
			Log:     "cannot update the base",
		},
		"Applied": {
			DB:      stubDocumentDB(),
			Applier: stubApplier(),
			Bases:   stubBaseStore(),
			Applies: 1,
			Sets:    1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var log bytes.Buffer

			if c.Viewer {
				c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, nil)
			}

			d := testDeps(c.DB, c.Applier, nil)
			d.log = slog.New(slog.NewTextHandler(&log, nil))

			if c.Bases != nil {
				d.bases = c.Bases
			}

			inp := d.newInput(t.Context(), NameInsertBlocks)

			branch := c.Branch
			if branch.IsNil() {
				branch = _stubMainBranchID
			}

			ops := make([]edit.Operation, 0, max(c.Ops, 1))
			ops = append(ops, edit.Delete("a"))

			for range c.Ops - 1 {
				ops = append(ops, edit.Delete("b"))
			}

			err := inp.ApplyEdit(docID, branch, ops)
			testutil.AssertEqualError(t, c.Err, err)

			// an edit that never landed has changed nothing to report.

			// a refusal the tools own, such as a protected branch, stops
			// before the batch is shipped. Otherwise it would land and be
			// undone by the persist behind it.
			assert.Len(t, c.Applier.ApplyCalls(), c.Applies)
			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), 1)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.Listings)

			if err != nil {
				return
			}

			if c.Bases != nil {
				assert.Len(t, c.Bases.SetCalls(), c.Sets)
			}

			if c.Log == "" {
				assert.Empty(t, log.String())
			} else {
				assert.Contains(t, log.String(), c.Log)
			}

			// a tool's write is a person's, never core's own: an
			// edit asking otherwise would land on a protected
			// branch, which is the one place a tool may not reach.
			// The persist credits the session's actor.
			if c.Applier != nil {
				for _, call := range c.Applier.ApplyCalls() {
					assert.False(t, call.System)
					assert.Equal(t, _testActor, call.Actor)
				}
			}
		})
	}
}

func Test_input_notifyTreeChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tree *TreeNotifierMock
	}{
		// a session without a notifier silently no-ops.
		"No notifier":         {},
		"Notifier configured": {Tree: &TreeNotifierMock{}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testDeps(nil, nil, c.Tree).newInput(t.Context(), NameCreateDocument).notifyTreeChange()

			if c.Tree == nil {
				return
			}

			ff := c.Tree.NotifyTreeChangeCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_FetchTagTree(t *testing.T) {
	t.Parallel()

	hiddenID := xid.New()
	tree := tag.Summaries{{
		ID:      _testTagID,
		TagName: _stubTagName,
		Documents: document.Summaries{
			{ID: _testDocID, DocumentName: _stubDocumentName},
			{ID: hiddenID, DocumentName: "Hidden"},
		},
	}}

	cc := map[string]struct {
		TreeErr    error
		IndexErr   error
		IndexCalls int
		Result     tag.Summaries
		Err        error
	}{
		"Error returned by DB.FetchTagTree": {
			TreeErr: assert.AnError,
			Err:     assert.AnError,
		},
		"Error returned by DB.FetchAccessIndex": {
			IndexErr:   assert.AnError,
			IndexCalls: 1,
			Err:        assert.AnError,
		},
		"Only the tagged documents the user can view": {
			IndexCalls: 1,
			Result: tag.Summaries{{
				ID:        _testTagID,
				TagName:   _stubTagName,
				Documents: document.Summaries{{ID: _testDocID, DocumentName: _stubDocumentName, Role: access.RoleEditor}},
			}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchAccessIndexFunc: stubAccessIndex(access.Index{
					Parents: map[xid.ID]null.Value[xid.ID]{_testDocID: {}, hiddenID: {}},
					Rules:   map[xid.ID]access.Rules{_testDocID: {Everyone: access.RoleEditor}},
				}, c.IndexErr),
				FetchTagTreeFunc: func(context.Context, string, string) (tag.Summaries, error) {
					return tree, c.TreeErr
				},
			}

			d := testDeps(db, nil, nil)
			got, err := d.newInput(t.Context(), NameListTags).FetchTagTree()
			testutil.AssertEqualError(t, c.Err, err)

			// the tree is scoped to the session's pair, so the hidden
			// flags are the user's.
			ff := db.FetchTagTreeCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, "user", ff[0].UserID)

			assertMemberRead(t, db.FetchOrganizationMemberRoleCalls())
			assert.Len(t, db.FetchAccessIndexCalls(), c.IndexCalls)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_input_FetchTag(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB        *DBMock
		ID        xid.ID
		Result    string
		Documents int
		Err       error
	}{
		"Error returned by db.FetchTagTree": {
			DB:  stubTagDB(assert.AnError),
			ID:  _testTagID,
			Err: assert.AnError,
		},
		"Unknown tag": {
			DB:  stubTagDB(nil),
			ID:  _unknownTagID,
			Err: fmt.Errorf("tag %s: %w", _unknownTagID, ErrUnknownTag),
		},
		"Known tag": {
			DB:     stubTagDB(nil),
			ID:     _otherTagID,
			Result: "Staging",
		},
		// a delete card counts every page the delete changes, so a
		// document hidden from the user stays on the tag.
		"Document hidden from the user": {
			DB:        stubTagDB(nil),
			ID:        _testTagID,
			Result:    _stubTagName,
			Documents: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.FetchAccessIndexFunc = stubAccessIndex(access.Index{}, nil)

			d := testDeps(c.DB, nil, nil)

			tg, err := d.newInput(t.Context(), NameDeleteTag).FetchTag(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchTagTreeCalls(), 1)
			assert.Empty(t, c.DB.FetchAccessIndexCalls())

			if err != nil {
				assert.Nil(t, tg)
				return
			}

			assert.Equal(t, c.Result, tg.TagName)
			assert.Len(t, tg.Documents, c.Documents)
		})
	}
}

func Test_input_FetchVariableTree(t *testing.T) {
	t.Parallel()

	man := stubVariableManager()

	tree, err := variableDeps(man).newInput(t.Context(), NameListVariables).FetchVariableTree()
	require.NoError(t, err)
	assert.Equal(t, stubVariableTree(), tree)

	ff := man.FetchTreeCalls()
	require.Len(t, ff, 1)
	assert.Equal(t, "org", ff[0].OrganizationID)
	assert.Equal(t, "user", ff[0].UserID)
}

func Test_input_VariableValues(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Man    *VariableManagerMock
		Texts  []string
		Calls  int
		Result map[string]string
		Err    error
	}{
		"No reference skips the tree": {
			Man:    stubVariableManager(),
			Texts:  []string{"up", "$__from"},
			Result: map[string]string{},
		},
		"Error returned by VariableManager.FetchTree": {
			Man:   failingTreeManager(),
			Texts: []string{"$region"},
			Calls: 1,
			Err:   assert.AnError,
		},
		"Successful values": {
			Man:    stubVariableManager(),
			Texts:  []string{"up", "$region"},
			Calls:  1,
			Result: map[string]string{"metric_range": "last_7_days", "region": "eu-west-1"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := variableDeps(c.Man).newInput(t.Context(), NameQueryDataSource).VariableValues(c.Texts...)
			assert.Len(t, c.Man.FetchTreeCalls(), c.Calls)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_input_SubstituteVariables(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Man    *VariableManagerMock
		Type   datasource.Type
		Texts  []string
		Calls  int
		Result []string
		Err    error
	}{
		"No reference skips the tree": {
			Man:    stubVariableManager(),
			Texts:  []string{"up", "$__from"},
			Result: []string{"up", "$__from"},
		},
		"Error returned by VariableManager.FetchTree": {
			Man:   failingTreeManager(),
			Texts: []string{"$region"},
			Calls: 1,
			Err:   assert.AnError,
		},
		"Successful substitution": {
			Man:    stubVariableManager(),
			Texts:  []string{"up", "$region $metric_range"},
			Calls:  1,
			Result: []string{"up", "eu-west-1 last_7_days"},
		},
		"Successful substitution into a string": {
			Man:    stubVariableManager(),
			Type:   datasource.TypeLoki,
			Texts:  []string{"{region=\"$region\"} # \"$region"},
			Calls:  1,
			Result: []string{"{region=\"eu-west-1\"} # \" "},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := variableDeps(c.Man).newInput(t.Context(), NameQueryDataSource).SubstituteVariables(c.Type, c.Texts...)
			assert.Len(t, c.Man.FetchTreeCalls(), c.Calls)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_input_FetchVariableGroup(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Man    *VariableManagerMock
		ID     xid.ID
		Result string
		Err    error
	}{
		"Error returned by VariableManager.FetchTree": {Man: failingTreeManager(), ID: _testVariableGroupID, Err: assert.AnError},
		"Unknown group": {
			Man: stubVariableManager(),
			ID:  _unknownVariableID,
			Err: fmt.Errorf("variable group %s: %w", _unknownVariableID, ErrUnknownVariableGroup),
		},
		"Known group": {Man: stubVariableManager(), ID: _testVariableGroupID, Result: "Environment"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			g, err := variableDeps(c.Man).newInput(t.Context(), NameDeleteVariableGroup).FetchVariableGroup(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Man.FetchTreeCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, g.GroupName)
		})
	}
}

func Test_input_FetchVariable(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Man    *VariableManagerMock
		ID     xid.ID
		Result string
		Err    error
	}{
		"Error returned by VariableManager.FetchTree": {Man: failingTreeManager(), ID: _testVariableID, Err: assert.AnError},
		"Unknown variable": {
			Man: stubVariableManager(),
			ID:  _unknownVariableID,
			Err: fmt.Errorf("variable %s: %w", _unknownVariableID, ErrUnknownVariable),
		},
		"Variable of the second group": {Man: stubVariableManager(), ID: _testVariableID, Result: "region"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			v, err := variableDeps(c.Man).newInput(t.Context(), NameDeleteVariable).FetchVariable(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Man.FetchTreeCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, v.Key)
		})
	}
}

func Test_input_CreateVariableGroup(t *testing.T) {
	t.Parallel()

	inp := variable.GroupCreateInput{GroupName: "Deploys", Color: "orange"}

	cc := map[string]struct {
		ManagerErr error
		Creates    int
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Created": {Creates: 1},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			man := stubVariableManager()
			db := &DBMock{CanManageResourceFunc: stubManager(c.ManagerErr)}
			d := variableDeps(man)
			d.db = db

			g, err := d.newInput(t.Context(), NameCreateVariableGroup).CreateVariableGroup(inp)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceVariables)

			ff := man.CreateGroupCalls()
			require.Len(t, ff, c.Creates)

			if err != nil {
				return
			}

			assert.Equal(t, _testVariableGroupID, g.ID)
			assert.Equal(t, inp, ff[0].Inp)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, "user", ff[0].UserID)
		})
	}
}

func Test_input_UpdateVariableGroup(t *testing.T) {
	t.Parallel()

	stub := func(err error) *VariableManagerMock {
		return &VariableManagerMock{
			UpdateGroupFunc: func(context.Context, xid.ID, variable.GroupUpdateInput, string) error {
				return err
			},
		}
	}

	cc := map[string]struct {
		Man        *VariableManagerMock
		ManagerErr error
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			Man:        stub(nil),
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by VariableManager.UpdateGroup": {
			Man: stub(assert.AnError),
			Err: assert.AnError,
		},
		"Not found": {
			Man: stub(errutil.ErrNotFound),
			Err: fmt.Errorf("variable group %s: %w", _testVariableGroupID, ErrUnknownVariableGroup),
		},
		"Successful call": {
			Man: stub(nil),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{CanManageResourceFunc: stubManager(c.ManagerErr)}
			d := variableDeps(c.Man)
			d.db = db

			err := d.newInput(t.Context(), NameUpdateVariableGroup).UpdateVariableGroup(_testVariableGroupID, variable.GroupUpdateInput{GroupName: null.StringFrom("Env")})
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceVariables)

			if c.ManagerErr != nil {
				assert.Empty(t, c.Man.UpdateGroupCalls())
				return
			}

			ff := c.Man.UpdateGroupCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testVariableGroupID, ff[0].ID)
			assert.Equal(t, variable.GroupUpdateInput{GroupName: null.StringFrom("Env")}, ff[0].Inp)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_DeleteVariableGroup(t *testing.T) {
	t.Parallel()

	stub := func(err error) *VariableManagerMock {
		return &VariableManagerMock{
			DeleteGroupFunc: func(context.Context, xid.ID, string) error {
				return err
			},
		}
	}

	cc := map[string]struct {
		Man        *VariableManagerMock
		ManagerErr error
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			Man:        stub(nil),
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by VariableManager.DeleteGroup": {
			Man: stub(assert.AnError),
			Err: assert.AnError,
		},
		"Not found": {
			Man: stub(errutil.ErrNotFound),
			Err: fmt.Errorf("variable group %s: %w", _testVariableGroupID, ErrUnknownVariableGroup),
		},
		"Successful call": {
			Man: stub(nil),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{CanManageResourceFunc: stubManager(c.ManagerErr)}
			d := variableDeps(c.Man)
			d.db = db

			err := d.newInput(t.Context(), NameDeleteVariableGroup).DeleteVariableGroup(_testVariableGroupID)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceVariables)

			if c.ManagerErr != nil {
				assert.Empty(t, c.Man.DeleteGroupCalls())
				return
			}

			ff := c.Man.DeleteGroupCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testVariableGroupID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_CreateVariable(t *testing.T) {
	t.Parallel()

	inp := variable.Input{GroupID: _testVariableGroupID, Key: "release"}

	cc := map[string]struct {
		Man        *VariableManagerMock
		ManagerErr error
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			Man:        stubVariableManager(),
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by VariableManager.CreateVariable": {
			Man: &VariableManagerMock{
				CreateVariableFunc: func(context.Context, variable.Input, string, string) (*variable.Variable, error) {
					return nil, assert.AnError
				},
			},
			Err: assert.AnError,
		},
		"Unknown group": {
			Man: &VariableManagerMock{
				CreateVariableFunc: func(context.Context, variable.Input, string, string) (*variable.Variable, error) {
					return nil, errutil.ErrNotFound
				},
			},
			Err: fmt.Errorf("variable group %s: %w", _testVariableGroupID, ErrUnknownVariableGroup),
		},
		"Created": {Man: stubVariableManager()},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{CanManageResourceFunc: stubManager(c.ManagerErr)}
			d := variableDeps(c.Man)
			d.db = db

			v, err := d.newInput(t.Context(), NameCreateVariable).CreateVariable(inp)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceVariables)

			if c.ManagerErr != nil {
				assert.Empty(t, c.Man.CreateVariableCalls())
				return
			}

			ff := c.Man.CreateVariableCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, inp, ff[0].Inp)
			assert.Equal(t, "user", ff[0].UserID)

			if err != nil {
				assert.Nil(t, v)
				return
			}

			assert.Equal(t, _testVariableID, v.ID)
		})
	}
}

func Test_input_UpdateVariable(t *testing.T) {
	t.Parallel()

	withUpdate := func(err error) *VariableManagerMock {
		m := stubVariableManager()
		m.UpdateVariableFunc = func(context.Context, xid.ID, variable.Input, string) error {
			return err
		}

		return m
	}

	cc := map[string]struct {
		Man         *VariableManagerMock
		ManagerErr  error
		GroupID     xid.ID
		TreeFetches int
		Err         error
	}{
		"Error returned by DB.CanManageResource": {
			Man:        withUpdate(nil),
			GroupID:    _testVariableGroupID,
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by VariableManager.UpdateVariable": {
			Man:     withUpdate(assert.AnError),
			GroupID: _testVariableGroupID,
			Err:     assert.AnError,
		},
		"Unknown group": {
			Man:         withUpdate(errutil.ErrNotFound),
			GroupID:     _unknownVariableID,
			TreeFetches: 1,
			Err:         fmt.Errorf("variable group %s: %w", _unknownVariableID, ErrUnknownVariableGroup),
		},
		"Unknown variable": {
			Man:         withUpdate(errutil.ErrNotFound),
			GroupID:     _testVariableGroupID,
			TreeFetches: 1,
			Err:         fmt.Errorf("variable %s: %w", _testVariableID, ErrUnknownVariable),
		},
		"Updated": {
			Man:     withUpdate(nil),
			GroupID: _testVariableGroupID,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			inp := variable.Input{GroupID: c.GroupID, Key: "zone"}

			db := &DBMock{CanManageResourceFunc: stubManager(c.ManagerErr)}
			d := variableDeps(c.Man)
			d.db = db

			err := d.newInput(t.Context(), NameUpdateVariable).UpdateVariable(_testVariableID, inp)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceVariables)

			if c.ManagerErr != nil {
				assert.Empty(t, c.Man.UpdateVariableCalls())
				return
			}

			assert.Len(t, c.Man.FetchTreeCalls(), c.TreeFetches)

			ff := c.Man.UpdateVariableCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testVariableID, ff[0].ID)
			assert.Equal(t, inp, ff[0].Inp)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_DeleteVariable(t *testing.T) {
	t.Parallel()

	stub := func(err error) *VariableManagerMock {
		return &VariableManagerMock{
			DeleteVariableFunc: func(context.Context, xid.ID, string) error {
				return err
			},
		}
	}

	cc := map[string]struct {
		Man        *VariableManagerMock
		ManagerErr error
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			Man:        stub(nil),
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by VariableManager.DeleteVariable": {
			Man: stub(assert.AnError),
			Err: assert.AnError,
		},
		"Not found": {
			Man: stub(errutil.ErrNotFound),
			Err: fmt.Errorf("variable %s: %w", _testVariableID, ErrUnknownVariable),
		},
		"Successful call": {
			Man: stub(nil),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{CanManageResourceFunc: stubManager(c.ManagerErr)}
			d := variableDeps(c.Man)
			d.db = db

			err := d.newInput(t.Context(), NameDeleteVariable).DeleteVariable(_testVariableID)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceVariables)

			if c.ManagerErr != nil {
				assert.Empty(t, c.Man.DeleteVariableCalls())
				return
			}

			ff := c.Man.DeleteVariableCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testVariableID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_SetVariableValue(t *testing.T) {
	t.Parallel()

	stub := func(err error) *VariableManagerMock {
		return &VariableManagerMock{
			SetValueFunc: func(context.Context, xid.ID, string, string, string) error {
				return err
			},
		}
	}

	cc := map[string]struct {
		Man *VariableManagerMock
		Err error
	}{
		"Error returned by VariableManager.SetValue": {
			Man: stub(assert.AnError),
			Err: assert.AnError,
		},
		"Not found": {
			Man: stub(errutil.ErrNotFound),
			Err: fmt.Errorf("variable %s: %w", _testVariableID, ErrUnknownVariable),
		},
		"Successful call": {
			Man: stub(nil),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := variableDeps(c.Man).newInput(t.Context(), NameSetVariableValue).SetVariableValue(_testVariableID, "x")
			testutil.AssertEqualError(t, c.Err, err)

			ff := c.Man.SetValueCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testVariableID, ff[0].ID)
			assert.Equal(t, "x", ff[0].Value)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, "user", ff[0].UserID)
		})
	}
}

func Test_input_SetVariableDefault(t *testing.T) {
	t.Parallel()

	stub := func(err error) *VariableManagerMock {
		return &VariableManagerMock{
			SetDefaultValueFunc: func(context.Context, xid.ID, string, string) error {
				return err
			},
		}
	}

	cc := map[string]struct {
		Man        *VariableManagerMock
		ManagerErr error
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			Man:        stub(nil),
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by VariableManager.SetDefaultValue": {
			Man: stub(assert.AnError),
			Err: assert.AnError,
		},
		"Not found": {
			Man: stub(errutil.ErrNotFound),
			Err: fmt.Errorf("variable %s: %w", _testVariableID, ErrUnknownVariable),
		},
		"Successful call": {
			Man: stub(nil),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{CanManageResourceFunc: stubManager(c.ManagerErr)}
			d := variableDeps(c.Man)
			d.db = db

			err := d.newInput(t.Context(), NameSetVariableValue).SetVariableDefault(_testVariableID, "x")
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, db, access.ResourceVariables)

			if c.ManagerErr != nil {
				assert.Empty(t, c.Man.SetDefaultValueCalls())
				return
			}

			ff := c.Man.SetDefaultValueCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testVariableID, ff[0].ID)
			assert.Equal(t, "x", ff[0].Value)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_ResetVariableValue(t *testing.T) {
	t.Parallel()

	stub := func(err error) *VariableManagerMock {
		return &VariableManagerMock{
			ResetValueFunc: func(context.Context, xid.ID, string, string) error {
				return err
			},
		}
	}

	cc := map[string]struct {
		Man *VariableManagerMock
		Err error
	}{
		"Error returned by VariableManager.ResetValue": {
			Man: stub(assert.AnError),
			Err: assert.AnError,
		},
		"Not found": {
			Man: stub(errutil.ErrNotFound),
			Err: fmt.Errorf("variable %s: %w", _testVariableID, ErrUnknownVariable),
		},
		"Successful call": {
			Man: stub(nil),
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			err := variableDeps(c.Man).newInput(t.Context(), NameSetVariableValue).ResetVariableValue(_testVariableID)
			testutil.AssertEqualError(t, c.Err, err)

			ff := c.Man.ResetValueCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testVariableID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, "user", ff[0].UserID)
		})
	}
}

func Test_input_FetchBranchTags(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		BranchID xid.ID
		Result   []tag.Tag
		Err      error
	}{
		"Error returned by DB.FetchBranchTags": {
			BranchID: _unknownBranchID,
			Err:      assert.AnError,
		},
		"Tags of the branch": {
			BranchID: _stubBranchID,
			Result:   []tag.Tag{{ID: _testTagID}},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := &DBMock{
				FetchBranchTagsFunc: func(_ context.Context, orgID string, documentID, branchID xid.ID) ([]tag.Tag, error) {
					if orgID != "org" || documentID != _testDocID || branchID != _stubBranchID {
						return nil, assert.AnError
					}

					return []tag.Tag{{ID: _testTagID}}, nil
				},
			}

			tags, err := testDeps(db, nil, nil).newInput(t.Context(), NameGetDocument).FetchBranchTags(_testDocID, c.BranchID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, db.FetchBranchTagsCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, tags)
		})
	}
}

func Test_input_CreateTag(t *testing.T) {
	t.Parallel()

	tg, err := tag.NewTag(tag.CreateInput{TagName: "Release", Color: "blue"}, "org", "user")
	require.NoError(t, err)

	cc := map[string]struct {
		DB         *DBMock
		ManagerErr error
		Notifies   int
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			DB:         &DBMock{},
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		// the repository's own refusal of a duplicate name passes through
		// untouched: it already names the clash.
		"Duplicate tag name": {
			DB: &DBMock{
				InsertTagFunc: func(context.Context, tag.Tag) error { return tag.ErrDuplicateTagName },
			},
			Err: tag.ErrDuplicateTagName,
		},
		"Created": {
			DB:       &DBMock{},
			Notifies: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tags := &TagNotifierMock{}
			c.DB.CanManageResourceFunc = stubManager(c.ManagerErr)

			d := testDeps(c.DB, nil, nil)
			d.tags = tags

			err := d.newInput(t.Context(), NameCreateTag).CreateTag(tg)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, c.DB, access.ResourceTags)

			if c.ManagerErr != nil {
				assert.Empty(t, c.DB.InsertTagCalls())
				assert.Empty(t, tags.NotifyTreeChangeCalls())

				return
			}

			assert.Len(t, tags.NotifyTreeChangeCalls(), c.Notifies)

			ff := c.DB.InsertTagCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, tg, ff[0].T)
		})
	}
}

func Test_input_UpdateTag(t *testing.T) {
	t.Parallel()

	stored := tag.Tag{ID: _testTagID, OrganizationID: "org", TagName: "Production", Color: "blue"}

	stubFetch := func(err error) func(context.Context, xid.ID, string) (*tag.Tag, error) {
		return func(context.Context, xid.ID, string) (*tag.Tag, error) {
			if err != nil {
				return nil, err
			}

			t := stored

			return &t, nil
		}
	}

	cc := map[string]struct {
		DB         *DBMock
		ManagerErr error
		Inp        tag.UpdateInput
		Updates    int
		Notifies   int
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			DB:         &DBMock{},
			ManagerErr: assert.AnError,
			Inp:        tag.UpdateInput{TagName: null.StringFrom("Release")},
			Err:        assert.AnError,
		},
		"Error returned by db.FetchTag": {
			DB:  &DBMock{FetchTagFunc: stubFetch(assert.AnError)},
			Inp: tag.UpdateInput{TagName: null.StringFrom("Release")},
			Err: assert.AnError,
		},
		"Unknown tag returned by db.FetchTag": {
			DB:  &DBMock{FetchTagFunc: stubFetch(errutil.ErrNotFound)},
			Inp: tag.UpdateInput{TagName: null.StringFrom("Release")},
			Err: fmt.Errorf("tag %s: %w", _testTagID, ErrUnknownTag),
		},
		"Invalid input": {
			DB:  &DBMock{FetchTagFunc: stubFetch(nil)},
			Inp: tag.UpdateInput{TagName: null.StringFrom("  ")},
			Err: tag.ErrInvalidTagName,
		},
		"Error returned by db.UpdateTag": {
			DB: &DBMock{
				FetchTagFunc:  stubFetch(nil),
				UpdateTagFunc: func(context.Context, tag.Tag) error { return assert.AnError },
			},
			Inp:     tag.UpdateInput{TagName: null.StringFrom("Release")},
			Updates: 1,
			Err:     assert.AnError,
		},
		"Unknown tag returned by db.UpdateTag": {
			DB: &DBMock{
				FetchTagFunc:  stubFetch(nil),
				UpdateTagFunc: func(context.Context, tag.Tag) error { return errutil.ErrNotFound },
			},
			Inp:     tag.UpdateInput{TagName: null.StringFrom("Release")},
			Updates: 1,
			Err:     fmt.Errorf("tag %s: %w", _testTagID, ErrUnknownTag),
		},
		"Updated": {
			DB:       &DBMock{FetchTagFunc: stubFetch(nil)},
			Inp:      tag.UpdateInput{TagName: null.StringFrom(" Release ")},
			Updates:  1,
			Notifies: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tags := &TagNotifierMock{}
			c.DB.CanManageResourceFunc = stubManager(c.ManagerErr)

			d := testDeps(c.DB, nil, nil)
			d.tags = tags

			err := d.newInput(t.Context(), NameUpdateTag).UpdateTag(_testTagID, c.Inp)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, c.DB, access.ResourceTags)

			if c.ManagerErr != nil {
				assert.Empty(t, c.DB.FetchTagCalls())
				assert.Empty(t, tags.NotifyTreeChangeCalls())

				return
			}

			assert.Len(t, tags.NotifyTreeChangeCalls(), c.Notifies)

			fetches := c.DB.FetchTagCalls()
			require.Len(t, fetches, 1)
			assert.Equal(t, _testTagID, fetches[0].ID)
			assert.Equal(t, "org", fetches[0].OrganizationID)

			updates := c.DB.UpdateTagCalls()
			require.Len(t, updates, c.Updates)

			if c.Updates == 0 {
				return
			}

			assert.Equal(t, tag.Tag{ID: _testTagID, OrganizationID: "org", TagName: "Release", Color: "blue"}, updates[0].T)
		})
	}
}

func Test_input_DeleteTag(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB         *DBMock
		ManagerErr error
		Notifies   int
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			DB:         &DBMock{},
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by db.DeleteTag": {
			DB: &DBMock{
				DeleteTagFunc: func(context.Context, xid.ID, string) error { return assert.AnError },
			},
			Err: assert.AnError,
		},
		"Unknown tag": {
			DB: &DBMock{
				DeleteTagFunc: func(context.Context, xid.ID, string) error { return errutil.ErrNotFound },
			},
			Err: fmt.Errorf("tag %s: %w", _testTagID, ErrUnknownTag),
		},
		"Deleted": {DB: &DBMock{}, Notifies: 1},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tags := &TagNotifierMock{}
			c.DB.CanManageResourceFunc = stubManager(c.ManagerErr)

			d := testDeps(c.DB, nil, nil)
			d.tags = tags

			err := d.newInput(t.Context(), NameDeleteTag).DeleteTag(_testTagID)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, c.DB, access.ResourceTags)

			if c.ManagerErr != nil {
				assert.Empty(t, c.DB.DeleteTagCalls())
				assert.Empty(t, tags.NotifyTreeChangeCalls())

				return
			}

			assert.Len(t, tags.NotifyTreeChangeCalls(), c.Notifies)

			ff := c.DB.DeleteTagCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, _testTagID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

// stubTagTx returns a transaction whose tag write reports changed or
// fails with writeErr, and whose later steps fail with the given errors.
func stubTagTx(changed bool, writeErr, recordErr, commitErr error) *TxMock {
	write := func(context.Context, string, xid.ID, xid.ID, xid.ID) (bool, error) {
		return changed, writeErr
	}

	return &TxMock{
		AssignBranchTagFunc:   write,
		UnassignBranchTagFunc: write,
		RecordDocumentTagChangeFunc: func(context.Context, activity.Actor, activity.Type, document.Document, xid.ID) error {
			return recordErr
		},
		CommitFunc: func() error { return commitErr },
	}
}

// assertTagRecord checks the one tag change the transaction recorded.
func assertTagRecord(t *testing.T, tx *TxMock, tp activity.Type, branchID, tagID xid.ID) {
	t.Helper()

	rr := tx.RecordDocumentTagChangeCalls()
	require.Len(t, rr, 1)
	assert.Equal(t, _testActor, rr[0].Actor)
	assert.Equal(t, tp, rr[0].Tp)
	assert.Equal(t, _testDocID, rr[0].Doc.ID)
	assert.Equal(t, branchID, rr[0].Doc.BranchID)
	assert.Equal(t, tagID, rr[0].TagID)
}

func Test_input_AssignTag(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB        *DBMock
		Tx        *TxMock
		BeginErr  error
		Viewer    bool
		Branch    xid.ID
		Listings  int
		Begins    int
		Assigns   int
		Entries   int
		Commits   int
		Rollbacks int
		Notifies  int
		Err       error
	}{
		"Viewer is refused before the write": {
			DB:     stubDocumentDB(),
			Tx:     stubTagTx(true, nil, nil, nil),
			Viewer: true,
			Branch: _stubBranchID,
			Err:    fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Unknown branch is refused before the write": {
			DB:       stubDocumentDB(),
			Tx:       stubTagTx(true, nil, nil, nil),
			Branch:   _unknownBranchID,
			Listings: 1,
			Err:      fmt.Errorf("branch %s: %w; the branches are main (%s), draft (%s)", _unknownBranchID, ErrUnknownBranch, _stubMainBranchID, _stubBranchID),
		},
		"Protected branch is refused before the write": {
			DB:       protectedDocumentDB(),
			Tx:       stubTagTx(true, nil, nil, nil),
			Branch:   _stubMainBranchID,
			Listings: 1,
			Err:      fmt.Errorf("branch main: %w; write to one of draft (%s)", _errBranchProtected, _stubBranchID),
		},
		"Error returned by db.BeginTx": {
			DB:       stubDocumentDB(),
			Tx:       stubTagTx(true, nil, nil, nil),
			BeginErr: assert.AnError,
			Branch:   _stubBranchID,
			Begins:   1,
			Err:      assert.AnError,
		},
		"Unknown tag": {
			DB:        stubDocumentDB(),
			Tx:        stubTagTx(false, errutil.ErrNotFound, nil, nil),
			Branch:    _stubBranchID,
			Begins:    1,
			Assigns:   1,
			Rollbacks: 1,
			Err:       fmt.Errorf("tag %s: %w", _testTagID, ErrUnknownTag),
		},
		"Error returned by Tx.AssignBranchTag": {
			DB:        stubDocumentDB(),
			Tx:        stubTagTx(false, assert.AnError, nil, nil),
			Branch:    _stubBranchID,
			Begins:    1,
			Assigns:   1,
			Rollbacks: 1,
			Err:       assert.AnError,
		},
		"Error returned by Tx.RecordDocumentTagChange": {
			DB:        stubDocumentDB(),
			Tx:        stubTagTx(true, nil, assert.AnError, nil),
			Branch:    _stubBranchID,
			Begins:    1,
			Assigns:   1,
			Entries:   1,
			Rollbacks: 1,
			Err:       assert.AnError,
		},
		"Error returned by Tx.Commit": {
			DB:        stubDocumentDB(),
			Tx:        stubTagTx(true, nil, nil, assert.AnError),
			Branch:    _stubBranchID,
			Begins:    1,
			Assigns:   1,
			Entries:   1,
			Commits:   1,
			Rollbacks: 1,
			Err:       assert.AnError,
		},
		"Tag the branch already carries records nothing": {
			DB:        stubDocumentDB(),
			Tx:        stubTagTx(false, nil, nil, nil),
			Branch:    _stubBranchID,
			Begins:    1,
			Assigns:   1,
			Commits:   1,
			Rollbacks: 1,
			Notifies:  1,
		},
		"Assigned and recorded": {
			DB:        stubDocumentDB(),
			Tx:        stubTagTx(true, nil, nil, nil),
			Branch:    _stubBranchID,
			Begins:    1,
			Assigns:   1,
			Entries:   1,
			Commits:   1,
			Rollbacks: 1,
			Notifies:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			tags := &TagNotifierMock{}

			if c.Viewer {
				c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, nil)
			}

			d := testDeps(c.DB, nil, nil)
			d.tags = tags
			inp := d.newInput(t.Context(), NameSetTagAssignment)

			err := inp.AssignTag(_testDocID, c.Branch, _testTagID)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), 1)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.Listings)
			assert.Len(t, c.DB.BeginTxCalls(), c.Begins)
			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollbacks)
			assert.Len(t, tags.NotifyTreeChangeCalls(), c.Notifies)
			assert.Len(t, tags.NotifyBranchTagsChangeCalls(), c.Notifies)

			ff := c.Tx.AssignBranchTagCalls()
			require.Len(t, ff, c.Assigns)

			if c.Assigns > 0 {
				assert.Equal(t, "org", ff[0].OrganizationID)
				assert.Equal(t, _testDocID, ff[0].DocumentID)
				assert.Equal(t, c.Branch, ff[0].BranchID)
				assert.Equal(t, _testTagID, ff[0].TagID)
			}

			if c.Entries > 0 {
				assertTagRecord(t, c.Tx, activity.TypeTagAssigned, c.Branch, _testTagID)
			} else {
				assert.Empty(t, c.Tx.RecordDocumentTagChangeCalls())
			}
		})
	}
}

func Test_input_UnassignTag(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB          *DBMock
		Tx          *TxMock
		BeginErr    error
		Viewer      bool
		Branch      xid.ID
		Tag         xid.ID
		Listings    int
		TreeFetches int
		Begins      int
		Unassigns   int
		Entries     int
		Commits     int
		Rollbacks   int
		Notifies    int
		Err         error
	}{
		"Viewer is refused before the write": {
			DB:     stubDocumentDB(),
			Tx:     stubTagTx(true, nil, nil, nil),
			Viewer: true,
			Branch: _stubBranchID,
			Tag:    _testTagID,
			Err:    fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Unknown branch is refused before the write": {
			DB:       stubTagDB(nil),
			Tx:       stubTagTx(true, nil, nil, nil),
			Branch:   _unknownBranchID,
			Tag:      _testTagID,
			Listings: 1,
			Err:      fmt.Errorf("branch %s: %w; the branches are main (%s), draft (%s)", _unknownBranchID, ErrUnknownBranch, _stubMainBranchID, _stubBranchID),
		},
		"Protected branch is refused before the write": {
			DB:       protectedDocumentDB(),
			Tx:       stubTagTx(true, nil, nil, nil),
			Branch:   _stubMainBranchID,
			Tag:      _testTagID,
			Listings: 1,
			Err:      fmt.Errorf("branch main: %w; write to one of draft (%s)", _errBranchProtected, _stubBranchID),
		},
		// the repository treats a tag the branch does not carry as
		// nothing to do, so an id naming nothing is caught here.
		"Unknown tag": {
			DB:          stubTagDB(nil),
			Tx:          stubTagTx(true, nil, nil, nil),
			Branch:      _stubBranchID,
			Tag:         _unknownTagID,
			TreeFetches: 1,
			Err:         fmt.Errorf("tag %s: %w", _unknownTagID, ErrUnknownTag),
		},
		"Error returned by db.FetchTagTree": {
			DB:          stubTagDB(assert.AnError),
			Tx:          stubTagTx(true, nil, nil, nil),
			Branch:      _stubBranchID,
			Tag:         _testTagID,
			TreeFetches: 1,
			Err:         assert.AnError,
		},
		"Error returned by db.BeginTx": {
			DB:          stubTagDB(nil),
			Tx:          stubTagTx(true, nil, nil, nil),
			BeginErr:    assert.AnError,
			Branch:      _stubBranchID,
			Tag:         _testTagID,
			TreeFetches: 1,
			Begins:      1,
			Err:         assert.AnError,
		},
		"Error returned by Tx.UnassignBranchTag": {
			DB:          stubTagDB(nil),
			Tx:          stubTagTx(false, assert.AnError, nil, nil),
			Branch:      _stubBranchID,
			Tag:         _testTagID,
			TreeFetches: 1,
			Begins:      1,
			Unassigns:   1,
			Rollbacks:   1,
			Err:         assert.AnError,
		},
		"Error returned by Tx.RecordDocumentTagChange": {
			DB:          stubTagDB(nil),
			Tx:          stubTagTx(true, nil, assert.AnError, nil),
			Branch:      _stubBranchID,
			Tag:         _testTagID,
			TreeFetches: 1,
			Begins:      1,
			Unassigns:   1,
			Entries:     1,
			Rollbacks:   1,
			Err:         assert.AnError,
		},
		"Error returned by Tx.Commit": {
			DB:          stubTagDB(nil),
			Tx:          stubTagTx(true, nil, nil, assert.AnError),
			Branch:      _stubBranchID,
			Tag:         _testTagID,
			TreeFetches: 1,
			Begins:      1,
			Unassigns:   1,
			Entries:     1,
			Commits:     1,
			Rollbacks:   1,
			Err:         assert.AnError,
		},
		"Tag the branch does not carry records nothing": {
			DB:          stubTagDB(nil),
			Tx:          stubTagTx(false, nil, nil, nil),
			Branch:      _stubBranchID,
			Tag:         _testTagID,
			TreeFetches: 1,
			Begins:      1,
			Unassigns:   1,
			Commits:     1,
			Rollbacks:   1,
			Notifies:    1,
		},
		"Unassigned and recorded": {
			DB:          stubTagDB(nil),
			Tx:          stubTagTx(true, nil, nil, nil),
			Branch:      _stubBranchID,
			Tag:         _testTagID,
			TreeFetches: 1,
			Begins:      1,
			Unassigns:   1,
			Entries:     1,
			Commits:     1,
			Rollbacks:   1,
			Notifies:    1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.BeginTxFunc = testutil.StubBeginTx[sqlutil.Tx](c.Tx, c.BeginErr)

			tags := &TagNotifierMock{}

			if c.Viewer {
				c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, nil)
			}

			d := testDeps(c.DB, nil, nil)
			d.tags = tags
			inp := d.newInput(t.Context(), NameSetTagAssignment)

			err := inp.UnassignTag(_testDocID, c.Branch, c.Tag)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), 1)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.Listings)
			assert.Len(t, c.DB.FetchTagTreeCalls(), c.TreeFetches)
			assert.Len(t, c.DB.BeginTxCalls(), c.Begins)
			assert.Len(t, c.Tx.CommitCalls(), c.Commits)
			assert.Len(t, c.Tx.RollbackCalls(), c.Rollbacks)
			assert.Len(t, tags.NotifyTreeChangeCalls(), c.Notifies)
			assert.Len(t, tags.NotifyBranchTagsChangeCalls(), c.Notifies)

			ff := c.Tx.UnassignBranchTagCalls()
			require.Len(t, ff, c.Unassigns)

			if c.Unassigns > 0 {
				assert.Equal(t, "org", ff[0].OrganizationID)
				assert.Equal(t, _testDocID, ff[0].DocumentID)
				assert.Equal(t, c.Branch, ff[0].BranchID)
				assert.Equal(t, c.Tag, ff[0].TagID)
			}

			if c.Entries > 0 {
				assertTagRecord(t, c.Tx, activity.TypeTagUnassigned, c.Branch, c.Tag)
			} else {
				assert.Empty(t, c.Tx.RecordDocumentTagChangeCalls())
			}
		})
	}
}

func Test_input_MoveTag(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		DB         *DBMock
		ManagerErr error
		Tag        xid.ID
		SortIndex  int
		Order      []xid.ID
		Notifies   int
		Err        error
	}{
		"Error returned by DB.CanManageResource": {
			DB:         stubTagDB(nil),
			Tag:        _testTagID,
			ManagerErr: assert.AnError,
			Err:        assert.AnError,
		},
		"Error returned by db.FetchTagTree": {
			DB:  stubTagDB(assert.AnError),
			Tag: _testTagID,
			Err: assert.AnError,
		},
		"Unknown tag": {
			DB:  stubTagDB(nil),
			Tag: _unknownTagID,
			Err: fmt.Errorf("tag %s: %w", _unknownTagID, ErrUnknownTag),
		},
		"Sort index past the last tag": {
			DB:        stubTagDB(nil),
			Tag:       _testTagID,
			SortIndex: 2,
			Err:       assert.AnError,
		},
		"Negative sort index": {
			DB:        stubTagDB(nil),
			Tag:       _testTagID,
			SortIndex: -1,
			Err:       assert.AnError,
		},
		"Error returned by db.UpdateTagTree": {
			DB: func() *DBMock {
				db := stubTagDB(nil)
				db.UpdateTagTreeFunc = func(context.Context, tag.Summaries, string) error {
					return assert.AnError
				}

				return db
			}(),
			Tag:       _testTagID,
			SortIndex: 1,
			Order:     []xid.ID{_otherTagID, _testTagID},
			Err:       assert.AnError,
		},
		"Moved": {
			DB:        stubTagDB(nil),
			Tag:       _testTagID,
			SortIndex: 1,
			Order:     []xid.ID{_otherTagID, _testTagID},
			Notifies:  1,
		},
		"Kept in place": {
			DB:        stubTagDB(nil),
			Tag:       _testTagID,
			SortIndex: 0,
			Order:     []xid.ID{_testTagID, _otherTagID},
			Notifies:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tags := &TagNotifierMock{}
			c.DB.CanManageResourceFunc = stubManager(c.ManagerErr)

			d := testDeps(c.DB, nil, nil)
			d.tags = tags

			err := d.newInput(t.Context(), NameUpdateTag).MoveTag(c.Tag, c.SortIndex)
			testutil.AssertEqualError(t, c.Err, err)

			assertResourceCall(t, c.DB, access.ResourceTags)

			if c.ManagerErr != nil {
				assert.Empty(t, c.DB.FetchTagTreeCalls())
				assert.Empty(t, c.DB.UpdateTagTreeCalls())

				return
			}

			assert.Len(t, c.DB.FetchTagTreeCalls(), 1)
			assert.Len(t, tags.NotifyTreeChangeCalls(), c.Notifies)

			ff := c.DB.UpdateTagTreeCalls()

			if c.Order == nil {
				assert.Empty(t, ff)
				return
			}

			require.Len(t, ff, 1)
			assert.Equal(t, "org", ff[0].OrganizationID)

			order := make([]xid.ID, 0, len(ff[0].Tree))
			for _, s := range ff[0].Tree {
				order = append(order, s.ID)
			}

			assert.Equal(t, c.Order, order)
		})
	}
}

func Test_input_notifyTagTreeChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tags *TagNotifierMock
	}{
		// a session without a notifier silently no-ops.
		"No notifier":         {},
		"Notifier configured": {Tags: &TagNotifierMock{}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			d := testDeps(nil, nil, nil)
			if c.Tags != nil {
				d.tags = c.Tags
			}

			d.newInput(t.Context(), NameCreateTag).notifyTagTreeChange()

			if c.Tags == nil {
				return
			}

			ff := c.Tags.NotifyTreeChangeCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_notifyBranchTagsChange(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tags *TagNotifierMock
	}{
		// a session without a notifier silently no-ops.
		"No notifier":         {},
		"Notifier configured": {Tags: &TagNotifierMock{}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			d := testDeps(nil, nil, nil)
			if c.Tags != nil {
				d.tags = c.Tags
			}

			d.newInput(t.Context(), NameSetTagAssignment).notifyBranchTagsChange(_testDocID, _stubBranchID)

			if c.Tags == nil {
				return
			}

			ff := c.Tags.NotifyBranchTagsChangeCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, _testDocID, ff[0].DocumentID)
			assert.Equal(t, _stubBranchID, ff[0].BranchID)
		})
	}
}

func Test_input_FetchHooks(t *testing.T) {
	t.Parallel()

	failing := stubHookDB()
	failing.FetchDocumentHooksByBranchIDFunc = func(context.Context, xid.ID, string) ([]hook.Hook, error) {
		return nil, assert.AnError
	}

	cc := map[string]struct {
		DB          *DBMock
		Branch      xid.ID
		Result      []hook.Hook
		Listings    int
		HookFetches int
		Err         error
	}{
		"Unknown branch": {
			DB:       stubHookDB(),
			Branch:   _unknownBranchID,
			Listings: 1,
			Err:      fmt.Errorf("branch %s: %w; the branches are main (%s), draft (%s)", _unknownBranchID, ErrUnknownBranch, _stubMainBranchID, _stubBranchID),
		},
		"Error returned by db.FetchDocumentHooksByBranchID": {
			DB:          failing,
			Branch:      _stubBranchID,
			HookFetches: 1,
			Err:         assert.AnError,
		},
		"Branch without hooks": {
			DB:          stubHookDB(),
			Branch:      _stubMainBranchID,
			Result:      []hook.Hook{},
			HookFetches: 1,
		},
		"Branch with hooks": {
			DB:          stubHookDB(),
			Branch:      _stubBranchID,
			Result:      []hook.Hook{*stubHook()},
			HookFetches: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := testDeps(c.DB, nil, nil).newInput(t.Context(), NameListHooks).FetchHooks(_testDocID, c.Branch)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), 1)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.Listings)

			ff := c.DB.FetchDocumentHooksByBranchIDCalls()
			require.Len(t, ff, c.HookFetches)

			if err != nil {
				assert.Nil(t, got)
				return
			}

			assert.Equal(t, c.Result, got)
			assert.Equal(t, c.Branch, ff[0].BranchID)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_input_FetchHook(t *testing.T) {
	t.Parallel()

	otherDocument := stubHook()
	otherDocument.DocumentID = null.ValueFrom(xid.New())

	deletedDocument := stubHook()
	deletedDocument.DocumentID = null.Value[xid.ID]{}

	cc := map[string]struct {
		DB       *DBMock
		ID       xid.ID
		RulesErr error
		Err      error
	}{
		"Error returned by DB.FetchDocumentRules": {
			DB:       stubHookDB(),
			ID:       _testHookID,
			RulesErr: assert.AnError,
			Err:      assert.AnError,
		},
		"Error returned by db.FetchDocumentHook": {
			DB: &DBMock{
				FetchDocumentHookFunc: func(context.Context, xid.ID, string) (*hook.Hook, error) {
					return nil, assert.AnError
				},
			},
			ID:  _testHookID,
			Err: assert.AnError,
		},
		"Unknown hook": {
			DB:  stubHookDB(),
			ID:  _unknownHookID,
			Err: fmt.Errorf("hook %s on document %s: %w", _unknownHookID, _testDocID, _errUnknownHook),
		},
		// the repository scopes by organisation, so another one's hook
		// is as absent as an id that names nothing.
		"Hook of another organisation": {
			DB: &DBMock{
				FetchDocumentHookFunc: func(context.Context, xid.ID, string) (*hook.Hook, error) {
					return nil, errutil.ErrNotFound
				},
			},
			ID:  _testHookID,
			Err: fmt.Errorf("hook %s on document %s: %w", _testHookID, _testDocID, _errUnknownHook),
		},
		"Hook of another document": {
			DB: &DBMock{
				FetchDocumentHookFunc: func(context.Context, xid.ID, string) (*hook.Hook, error) {
					return otherDocument, nil
				},
			},
			ID:  _testHookID,
			Err: fmt.Errorf("hook %s on document %s: %w", _testHookID, _testDocID, _errUnknownHook),
		},
		"Hook of a deleted document": {
			DB: &DBMock{
				FetchDocumentHookFunc: func(context.Context, xid.ID, string) (*hook.Hook, error) {
					return deletedDocument, nil
				},
			},
			ID:  _testHookID,
			Err: fmt.Errorf("hook %s on document %s: %w", _testHookID, _testDocID, _errUnknownHook),
		},
		"Known hook": {
			DB: stubHookDB(),
			ID: _testHookID,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, c.RulesErr)

			d := testDeps(c.DB, nil, nil)

			hk, err := d.newInput(t.Context(), NameUpdateHook).FetchHook(_testDocID, c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			if c.RulesErr != nil {
				assert.Empty(t, c.DB.FetchDocumentHookCalls())
				return
			}

			ff := c.DB.FetchDocumentHookCalls()
			require.Len(t, ff, 1)
			assert.Equal(t, c.ID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)

			if err != nil {
				assert.Nil(t, hk)
				return
			}

			assert.Equal(t, stubHook(), hk)
		})
	}
}

func Test_input_CreateHook(t *testing.T) {
	t.Parallel()

	scheduled := processor.Settings(`{"duration":"custom","schedule":"` + _stubSchedule + `"}`)

	failing := stubHookManager()
	failing.CreateHookFunc = func(context.Context, hook.CreateInput, xid.ID, string, activity.Actor) (*hook.Hook, error) {
		return nil, assert.AnError
	}

	blockless := stubHookManager()
	blockless.CreateHookFunc = func(context.Context, hook.CreateInput, xid.ID, string, activity.Actor) (*hook.Hook, error) {
		return nil, hook.ErrBlockNotFound
	}

	cc := map[string]struct {
		DB       *DBMock
		Man      *HookManagerMock
		Viewer   bool
		Branch   xid.ID
		BlockUID string
		Type     hook.Type
		Settings processor.Settings
		Listings int
		Inserts  int
		Err      error
	}{
		"Viewer is refused before anything is created": {
			DB:       stubHookDB(),
			Branch:   _stubBranchID,
			Type:     hook.TypeScheduledReminder,
			Settings: scheduled,
			Viewer:   true,
			Err:      fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Unknown branch is refused before anything is created": {
			DB:       stubHookDB(),
			Branch:   _unknownBranchID,
			Type:     hook.TypeScheduledReminder,
			Settings: scheduled,
			Listings: 1,
			Err:      fmt.Errorf("branch %s: %w; the branches are main (%s), draft (%s)", _unknownBranchID, ErrUnknownBranch, _stubMainBranchID, _stubBranchID),
		},
		"Protected branch is refused before anything is created": {
			DB:       protectedDocumentDB(),
			Branch:   _stubMainBranchID,
			Type:     hook.TypeScheduledReminder,
			Settings: scheduled,
			Listings: 1,
			Err:      fmt.Errorf("branch main: %w; write to one of draft (%s)", _errBranchProtected, _stubBranchID),
		},
		"Unknown block": {
			DB:       stubHookDB(),
			Man:      blockless,
			Branch:   _stubBranchID,
			BlockUID: "nope",
			Type:     hook.TypeScheduledReminder,
			Settings: scheduled,
			Inserts:  1,
			Err:      fmt.Errorf("block %s: %w", "nope", _errUnknownBlock),
		},
		"GitHub tracking without the app": {
			DB:       stubHookDB(),
			Branch:   _stubBranchID,
			Type:     hook.TypeGithubTracking,
			Settings: processor.Settings(`{"repository":"r","branch":"main","paths":["a"]}`),
			Err:      fmt.Errorf("%s: %w", hook.TypeGithubTracking, github.ErrNotConfigured),
		},
		"URL watcher without changedetection": {
			DB:       stubHookDB(),
			Branch:   _stubBranchID,
			Type:     hook.TypeURLWatcher,
			Settings: processor.Settings(`{"url":"https://example.com"}`),
			Err:      fmt.Errorf("%s: %w", hook.TypeURLWatcher, webchange.ErrNotConfigured),
		},
		"Error returned by hookMan.CreateHook": {
			DB:       stubHookDB(),
			Man:      failing,
			Branch:   _stubBranchID,
			Type:     hook.TypeScheduledReminder,
			Settings: scheduled,
			Inserts:  1,
			Err:      assert.AnError,
		},
		"Created on the document": {
			DB:       stubHookDB(),
			Branch:   _stubBranchID,
			Type:     hook.TypeScheduledReminder,
			Settings: scheduled,
			Inserts:  1,
		},
		"Created on a block": {
			DB:       stubHookDB(),
			Branch:   _stubBranchID,
			BlockUID: _stubContentUID,
			Type:     hook.TypeScheduledReminder,
			Settings: scheduled,
			Inserts:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Viewer {
				c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, nil)
			}

			d := hookDeps(c.DB, c.Man)
			inp := d.newInput(t.Context(), NameCreateHook)

			hk, err := inp.CreateHook(_testDocID, c.Branch, c.BlockUID, c.Type, c.Settings)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentByBranchIDCalls(), 1)
			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.Listings)

			ff := d.hookMan.(*HookManagerMock).CreateHookCalls()
			require.Len(t, ff, c.Inserts)

			// the write is credited to the user the assistant acts for.
			for _, call := range ff {
				assert.Equal(t, _testActor, call.Actor)
			}

			if err != nil {
				assert.Nil(t, hk)
				return
			}

			assert.Equal(t, c.Type, ff[0].Ci.Type)
			assert.Equal(t, _testDocID, ff[0].DocumentID)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, c.Type, hk.Type)
			assert.Equal(t, null.ValueFrom(_testDocID), hk.DocumentID)
			assert.Equal(t, null.ValueFrom(c.Branch), hk.BranchID)
			assert.Equal(t, null.StringFrom("org"), hk.OrganizationID)
			assert.Equal(t, null.NewString(c.BlockUID, c.BlockUID != ""), hk.BlockID)
			assert.Equal(t, c.Settings, hk.Settings)
		})
	}
}

func Test_input_UpdateHook(t *testing.T) {
	t.Parallel()

	failing := stubHookManager()
	failing.UpdateHookFunc = func(context.Context, xid.ID, xid.ID, string, hook.UpdateInput, activity.Actor) (*hook.Hook, error) {
		return nil, assert.AnError
	}

	cc := map[string]struct {
		DB       *DBMock
		Man      *HookManagerMock
		Viewer   bool
		Settings processor.Settings
		Updates  int
		Err      error
	}{
		"Viewer is refused before the write": {
			DB:       stubHookDB(),
			Settings: processor.Settings(`{"duration":"custom","schedule":"2031-01-01T00:00:00Z"}`),
			Viewer:   true,
			Err:      fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Error returned by hookMan.UpdateHook": {
			DB:       stubHookDB(),
			Man:      failing,
			Settings: processor.Settings(`{"duration":"custom","schedule":"2031-01-01T00:00:00Z"}`),
			Updates:  1,
			Err:      assert.AnError,
		},
		"Updated and recorded": {
			DB:       stubHookDB(),
			Settings: processor.Settings(`{"duration":"custom","schedule":"2031-01-01T00:00:00Z"}`),
			Updates:  1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Viewer {
				c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, nil)
			}

			d := hookDeps(c.DB, c.Man)
			inp := d.newInput(t.Context(), NameUpdateHook)
			hk := stubHook()

			err := inp.UpdateHook(hk, c.Settings)
			testutil.AssertEqualError(t, c.Err, err)

			ff := d.hookMan.(*HookManagerMock).UpdateHookCalls()
			require.Len(t, ff, c.Updates)

			// the write is credited to the user the assistant acts for.
			for _, call := range ff {
				assert.Equal(t, _testActor, call.Actor)
			}

			if err != nil {
				return
			}

			// the hook handed in takes the stored one.
			assert.Equal(t, hk.ID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, c.Settings, ff[0].UI.Settings)
			assert.Equal(t, c.Settings, hk.Settings)
			assert.True(t, hk.UpdatedAt.Valid)
		})
	}
}

func Test_input_ResetHook(t *testing.T) {
	t.Parallel()

	failing := stubHookManager()
	failing.ResetHookFunc = func(context.Context, xid.ID, xid.ID, string, activity.Actor) (*hook.Hook, error) {
		return nil, assert.AnError
	}

	cc := map[string]struct {
		DB      *DBMock
		Man     *HookManagerMock
		Viewer  bool
		Hook    *hook.Hook
		Updates int
		Err     error
	}{
		"Viewer is refused before the write": {
			DB:     stubHookDB(),
			Hook:   stubHook(),
			Viewer: true,
			Err:    fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Error returned by hookMan.ResetHook": {
			DB:      stubHookDB(),
			Man:     failing,
			Hook:    stubHook(),
			Updates: 1,
			Err:     assert.AnError,
		},
		"Reset and recorded": {
			DB:      stubHookDB(),
			Hook:    stubHook(),
			Updates: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Viewer {
				c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, nil)
			}

			d := hookDeps(c.DB, c.Man)
			inp := d.newInput(t.Context(), NameUpdateHook)

			err := inp.ResetHook(c.Hook)
			testutil.AssertEqualError(t, c.Err, err)

			ff := d.hookMan.(*HookManagerMock).ResetHookCalls()
			require.Len(t, ff, c.Updates)

			if err != nil {
				return
			}

			// the hook handed in takes the stored one.
			assert.Equal(t, c.Hook.ID, ff[0].ID)
			assert.Equal(t, "org", ff[0].OrganizationID)
			assert.Equal(t, _testActor, ff[0].Actor)
			assert.True(t, c.Hook.UpdatedAt.Valid)
		})
	}
}

func Test_input_DeleteHook(t *testing.T) {
	t.Parallel()

	failing := stubHookManager()
	failing.DeleteHookFunc = func(context.Context, xid.ID, xid.ID, string, activity.Actor) error {
		return assert.AnError
	}

	cc := map[string]struct {
		DB       *DBMock
		Man      *HookManagerMock
		Viewer   bool
		Hook     *hook.Hook
		Listings int
		Deletes  int
		Err      error
	}{
		"Viewer is refused before the write": {
			DB:     stubHookDB(),
			Hook:   stubHook(),
			Viewer: true,
			Err:    fmt.Errorf("document %s needs the editor role: %w; ask one of its admins for it", _testDocID, access.ErrInsufficientRole),
		},
		"Error returned by db.FetchDocumentByBranchID": {
			DB:   failingDocumentDB(),
			Hook: stubHook(),
			Err:  assert.AnError,
		},
		"Protected branch is refused before the delete": {
			DB:       protectedDocumentDB(),
			Hook:     stubHook(),
			Listings: 1,
			Err:      fmt.Errorf("branch main: %w; write to one of draft (%s)", _errBranchProtected, _stubBranchID),
		},
		"Hook without a branch is deleted": {
			DB: failingDocumentDB(),
			Hook: func() *hook.Hook {
				hk := stubHook()
				hk.BranchID = null.Value[xid.ID]{}

				return hk
			}(),
			Deletes: 1,
		},
		"Error returned by hookMan.DeleteHook": {
			DB:      stubHookDB(),
			Man:     failing,
			Hook:    stubHook(),
			Deletes: 1,
			Err:     assert.AnError,
		},
		"Deleted and recorded": {
			DB:      stubHookDB(),
			Hook:    stubHook(),
			Deletes: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			if c.Viewer {
				c.DB.FetchDocumentRulesFunc = stubRules(access.RoleViewer, nil)
			}

			d := hookDeps(c.DB, c.Man)
			inp := d.newInput(t.Context(), NameDeleteHook)

			err := inp.DeleteHook(c.Hook)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.DB.FetchDocumentBranchesCalls(), c.Listings)

			ff := d.hookMan.(*HookManagerMock).DeleteHookCalls()
			require.Len(t, ff, c.Deletes)

			// the write is credited to the user the assistant acts for.
			for _, call := range ff {
				assert.Equal(t, _testActor, call.Actor)
			}

			if err != nil {
				return
			}

			assert.Equal(t, _testHookID, ff[0].ID)
			assert.Equal(t, _testDocID, ff[0].DocumentID)
			assert.Equal(t, "org", ff[0].OrganizationID)
		})
	}
}

func Test_branchLabels(t *testing.T) {
	t.Parallel()

	mainID, draftID := xid.New(), xid.New()
	branches := []document.BranchSummary{
		{BranchID: mainID, BranchName: "main", Default: true, Protected: true},
		{BranchID: draftID, BranchName: "draft"},
	}

	assert.Equal(t, "main ("+mainID.String()+"), draft ("+draftID.String()+")", branchLabels(branches))
	assert.Empty(t, branchLabels(nil))
}
