package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	"github.com/oxynote/oxynote/server/core/internal/assistant/markup"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// _stubContentUID is the uid of the paragraph stubContentDB answers
// with.
const _stubContentUID = "a"

// _stubMetricUID is the uid of the metric stubSimulationRoot holds.
const _stubMetricUID = "m"

// stubContentDB answers content reads with a paragraph and a callout
// holding a paragraph.
func stubContentDB() *DBMock {
	return stubRootDB(stubContentRoot(), nil)
}

// stubContentRoot is the content stubContentDB answers with: a
// paragraph, then a callout holding one.
func stubContentRoot() document.RootBlock {
	return document.RootBlock{
		Content: []document.Block{
			{
				Type:    document.BlockNodeParagraph,
				Attrs:   document.Attributes{document.AttrUID: _stubContentUID},
				Content: []document.Block{{Type: document.BlockNodeText, Text: "hello"}},
			},
			{
				Type:  document.BlockNodeCalloutBlock,
				Attrs: document.Attributes{document.AttrUID: "c", document.AttrIcon: "lucide:info"},
				Content: []document.Block{{
					Type:    document.BlockNodeParagraph,
					Attrs:   document.Attributes{document.AttrUID: "cp"},
					Content: []document.Block{{Type: document.BlockNodeText, Text: "inside"}},
				}},
			},
		},
	}
}

// stubSimulationRoot is content holding one metric whose data has
// arrived: it still names its preset and its simulation is switched off.
func stubSimulationRoot() document.RootBlock {
	return document.RootBlock{
		Content: []document.Block{
			{
				Type:  document.BlockNodeMetricGrid,
				Attrs: document.Attributes{document.AttrUID: "g"},
				Content: []document.Block{
					{
						Type: document.BlockNodeMetricBlock,
						Attrs: document.Attributes{
							document.AttrUID:              _stubMetricUID,
							document.AttrSimulationPreset: "cpu_usage",
							document.AttrSimulationActive: false,
						},
					},
				},
			},
		},
	}
}

// stubRootDB answers content reads with the given tree. err makes the
// branch fetch fail.
func stubRootDB(root document.RootBlock, err error) *DBMock {
	db := stubDocumentDB()
	fetch := db.FetchDocumentFunc
	fetchBranch := db.FetchDocumentBranchFunc

	// the document fetches carry the branch's content, which is what a
	// branch read and get_document use; err makes the branch fetch fail.
	db.FetchDocumentFunc = func(ctx context.Context, id xid.ID, orgID, branchName string) (*document.Document, error) {
		doc, ferr := fetch(ctx, id, orgID, branchName)
		if ferr != nil {
			return nil, ferr
		}

		doc.Content = root

		return doc, nil
	}

	db.FetchDocumentBranchFunc = func(ctx context.Context, docID, branchID xid.ID, orgID string) (*document.Document, error) {
		if err != nil {
			return nil, err
		}

		doc, ferr := fetchBranch(ctx, docID, branchID, orgID)
		if ferr != nil {
			return nil, ferr
		}

		doc.Content = root

		return doc, nil
	}

	return db
}

// targetArgs is the document_id and branch_id pair every content tool
// is called with, naming the test document on the given branch.
func targetArgs(branchID xid.ID) string {
	return `"document_id":"` + _testDocID.String() + `","branch_id":"` + branchID.String() + `"`
}

// stubTableRoot is content holding a table: a header row of two cells,
// then one row of two, whose owner cell holds owner.
func stubTableRoot(owner string) document.RootBlock {
	cell := func(typ document.BlockNodeType, uid, text string) document.Block {
		return document.Block{
			Type:  typ,
			Attrs: document.Attributes{document.AttrUID: uid},
			Content: []document.Block{{
				Type:    document.BlockNodeParagraph,
				Content: []document.Block{{Type: document.BlockNodeText, Text: text}},
			}},
		}
	}

	return document.RootBlock{Content: []document.Block{{
		Type:  document.BlockNodeTable,
		Attrs: document.Attributes{document.AttrUID: "t"},
		Content: []document.Block{
			{
				Type:  document.BlockNodeTableRow,
				Attrs: document.Attributes{document.AttrUID: "r0"},
				Content: []document.Block{
					cell(document.BlockNodeTableHeader, "h0", "Service"),
					cell(document.BlockNodeTableHeader, "h1", "Owner"),
				},
			},
			{
				Type:  document.BlockNodeTableRow,
				Attrs: document.Attributes{document.AttrUID: "r1"},
				Content: []document.Block{
					cell(document.BlockNodeTableCell, "c0", "api"),
					cell(document.BlockNodeTableCell, "c1", owner),
				},
			},
		},
	}}}
}

// stubTableInput answers branch reads with stubTableRoot.
func stubTableInput() *InputMock {
	inp := stubDocumentInput()
	fetch := inp.FetchBranchFunc

	inp.FetchBranchFunc = func(documentID, branchID xid.ID) (*document.Document, error) {
		doc, err := fetch(documentID, branchID)
		if err != nil {
			return nil, err
		}

		doc.Content = stubTableRoot("Ada")

		return doc, nil
	}

	return inp
}

// hasNewIDs checks a write returned n ids, none of them stubTableRoot's.
func hasNewIDs(n int) func(*testing.T, any) {
	return func(t *testing.T, res any) {
		t.Helper()

		out, ok := res.(blockIDsResult)
		require.True(t, ok)
		require.Len(t, out.BlockUIDs, n)

		for _, id := range out.BlockUIDs {
			_, found := stubTableRoot("Ada").FindByUID(id)
			assert.False(t, found, id)
		}
	}
}

// blockCase is one call of a block write and what it should come to.
type blockCase struct {
	Tool Tool

	// Root is the stored content. Empty takes stubContentRoot.
	Root document.RootBlock

	// Base is the caller's base of the branch. A block it does not hold
	// reads as stored.
	Base document.RootBlock

	// FetchErr, BaseErr, CheckErr and ApplyErr are what
	// Input.FetchBranch, Input.FetchBaseBlock, Input.CheckDataSources and
	// Input.ApplyEdit fail with.
	FetchErr error
	BaseErr  error
	CheckErr error
	ApplyErr error

	// Result, when set, is the whole expected result.
	Result any

	// Check, when set, checks the result instead.
	Check func(t *testing.T, res any)

	// Ops are the operations the write should send, in order, each
	// given by a piece of its JSON. Empty skips the check.
	Ops []string

	// FetchCalls, LiveCalls, BaseCalls, CheckCalls and ApplyCalls are
	// how many times the write reaches each collaborator.
	FetchCalls int
	LiveCalls  int
	BaseCalls  int
	CheckCalls int
	ApplyCalls int

	Err error
}

// runBlockCase runs a block write over a stub input and asserts the shared
// outcome.
func runBlockCase(t *testing.T, c blockCase) {
	t.Helper()

	root := c.Root
	if root.Content == nil {
		root = stubContentRoot()
	}

	fetch := func(documentID, branchID xid.ID) (*document.Document, error) {
		if c.FetchErr != nil {
			return nil, c.FetchErr
		}

		doc := stubBranchDocument(documentID, "org", branchID, document.DefaultBranch)
		doc.Content = root

		return doc, nil
	}

	inp := &InputMock{
		FetchBranchFunc:     fetch,
		FetchLiveBranchFunc: fetch,
		FetchBaseBlockFunc: func(_ xid.ID, stored document.Block) (document.Block, error) {
			if c.BaseErr != nil {
				return document.Block{}, c.BaseErr
			}

			if uid, ok := stored.UID(); ok {
				if b, ok := c.Base.FindByUID(uid); ok {
					return b, nil
				}
			}

			return stored, nil
		},
		CheckDataSourcesFunc: func([]document.Block) error { return c.CheckErr },
		ApplyEditFunc:        func(xid.ID, xid.ID, []edit.Operation) error { return c.ApplyErr },
	}

	res, err := c.Tool.Exec(inp)
	testutil.AssertEqualError(t, c.Err, err)

	assert.Len(t, inp.FetchBranchCalls(), c.FetchCalls)
	assert.Len(t, inp.FetchLiveBranchCalls(), c.LiveCalls)
	assert.Len(t, inp.FetchBaseBlockCalls(), c.BaseCalls)
	assert.Len(t, inp.CheckDataSourcesCalls(), c.CheckCalls)
	assert.Len(t, inp.ApplyEditCalls(), c.ApplyCalls)

	if err != nil {
		return
	}

	switch {
	case c.Check != nil:
		c.Check(t, res)
	case c.Result != nil:
		assert.Equal(t, c.Result, res)
	default:
		// without an exact result, the ids are those of the applied
		// blocks.
		out, ok := res.(blockIDsResult)
		require.True(t, ok)

		var applied []document.Block

		for _, op := range inp.ApplyEditCalls()[0].Ops {
			applied = append(applied, *op.Block)
		}

		assert.Equal(t, markup.IDs(applied), out.BlockUIDs)
	}

	if len(c.Ops) == 0 {
		return
	}

	ff := inp.ApplyEditCalls()
	require.Len(t, ff, 1)
	assert.Equal(t, _testDocID, ff[0].DocumentID)
	require.Len(t, ff[0].Ops, len(c.Ops))

	for i, want := range c.Ops {
		raw, err := json.Marshal(ff[0].Ops[i])
		require.NoError(t, err)

		assert.Contains(t, string(raw), want, "operation %d", i+1)
	}
}

func Test_insertBlocks_Info(t *testing.T) {
	t.Parallel()

	info := insertBlocks{}.Info()

	assert.Equal(t, Traits{Write: true}, info.Traits)

	assert.Equal(t, NameInsertBlocks, info.Name)
	assert.Equal(t, []string{"document_id", "branch_id", "position", "content"}, info.Required)
}

func Test_insertBlocks_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tool insertBlocks
		Err  error
	}{
		"Document id is required": {
			Tool: insertBlocks{Position: _positionEnd, Content: "<p>x</p>"},
			Err:  errors.New("document_id is required"),
		},
		"Position is required": {
			Tool: insertBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, Content: "<p>x</p>"},
			Err:  errors.New("position is required"),
		},
		"Reference block uid is required": {
			Tool: insertBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, Position: _positionAfter, Content: "<p>x</p>"},
			Err:  errors.New("reference_block_uid is required"),
		},
		// a reference only means something beside a block.
		"Reference block uid at an end of the document": {
			Tool: insertBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, Position: _positionEnd, ReferenceBlockUID: "a", Content: "<p>x</p>"},
			Err:  assert.AnError,
		},
		"Content is required": {
			Tool: insertBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, Position: _positionEnd},
			Err:  errors.New("content is required"),
		},
		"Valid arguments": {
			Tool: insertBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, Position: _positionEnd, Content: "<p>x</p>"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Tool.Validate())
		})
	}
}

func Test_insertBlocks_Summary(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}

	cc := map[string]struct {
		Input  *InputMock
		Tool   insertBlocks
		Result string
		Err    error
	}{
		"Error returned by Input.AllowsDocumentRole": {
			Input: refuseEditor(stubDocumentInput()),
			Tool:  insertBlocks{docTarget: target, Position: _positionEnd, Content: "<p>a</p>"},
			Err:   assert.AnError,
		},
		"At the start": {
			Input:  stubDocumentInput(),
			Tool:   insertBlocks{docTarget: target, Position: _positionStart, Content: "<p>a</p><p>b</p>"},
			Result: "Insert 2 blocks at the start of Runbook",
		},
		"At the end": {
			Input:  stubDocumentInput(),
			Tool:   insertBlocks{docTarget: target, Position: _positionEnd, Content: "<p>a</p>"},
			Result: "Insert 1 block at the end of Runbook",
		},
		"Beside a block": {
			Input:  stubDocumentInput(),
			Tool:   insertBlocks{docTarget: target, Position: _positionAfter, ReferenceBlockUID: "a", Content: "<p>a</p>"},
			Result: "Insert 1 block after a block in Runbook",
		},
		"Malformed content": {
			Input: stubDocumentInput(),
			Tool:  insertBlocks{docTarget: target, Position: _positionEnd, Content: "<p>a"},
			Err:   assert.AnError,
		},
		"Error returned by Input.FetchBranch": {
			Input: &InputMock{
				FetchBranchFunc: func(xid.ID, xid.ID) (*document.Document, error) { return nil, assert.AnError },
			},
			Tool: insertBlocks{docTarget: target, Position: _positionEnd, Content: "<p>a</p>"},
			Err:  assert.AnError,
		},
		"Beside a row of a table": {
			Input:  stubTableInput(),
			Tool:   insertBlocks{docTarget: target, Position: _positionAfter, ReferenceBlockUID: "r1", Content: "<tr><td>a</td><td>b</td></tr>"},
			Result: "Insert content after a block in Runbook",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := c.Tool.Summary(c.Input)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Input.FetchBranchCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, ActionSummary{
				Tool:         NameInsertBlocks,
				DocumentID:   _testDocID,
				DocumentName: _stubDocumentName,
				Summary:      c.Result,
			}, got)
		})
	}
}

func Test_insertBlocks_Exec(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}
	two := "<p>one</p><p>two</p>"

	cc := map[string]blockCase{
		"Malformed content": {
			Tool:       insertBlocks{docTarget: target, Position: _positionEnd, Content: "<p>x"},
			FetchCalls: 1,
			Err:        assert.AnError,
		},
		// an insert writes new blocks, so an id names nothing.
		"Element with an id": {
			Tool:       insertBlocks{docTarget: target, Position: _positionEnd, Content: `<p id="a">x</p>`},
			FetchCalls: 1,
			Err:        assert.AnError,
		},
		"Content holding no block": {
			Tool:       insertBlocks{docTarget: target, Position: _positionEnd, Content: "  \n "},
			FetchCalls: 1,
			Err:        assert.AnError,
		},
		"Error returned by Input.CheckDataSources": {
			Tool:       insertBlocks{docTarget: target, Position: _positionEnd, Content: two},
			FetchCalls: 1,
			CheckErr:   assert.AnError,
			CheckCalls: 1,
			Err:        assert.AnError,
		},
		"Error returned by Input.ApplyEdit": {
			Tool:       insertBlocks{docTarget: target, Position: _positionEnd, Content: two},
			FetchCalls: 1,
			ApplyErr:   assert.AnError,
			CheckCalls: 1,
			ApplyCalls: 1,
			Err:        assert.AnError,
		},
		// the rest go after the first, since each append would land
		// before an empty paragraph the write itself put last.
		"Appended in order": {
			Tool:       insertBlocks{docTarget: target, Position: _positionEnd, Content: two},
			FetchCalls: 1,
			Ops:        []string{`"kind":"append","block":{"type":"paragraph","content":[{"type":"text","text":"one"}]`, `"kind":"insert","position":"after"`},
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Prepended with the rest chained after the first": {
			Tool:       insertBlocks{docTarget: target, Position: _positionStart, Content: two},
			FetchCalls: 1,
			Ops:        []string{`"kind":"prepend"`, `"kind":"insert","position":"after"`},
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Inserted before a block": {
			Tool:       insertBlocks{docTarget: target, Position: _positionBefore, ReferenceBlockUID: "a", Content: two},
			FetchCalls: 1,
			Ops:        []string{`"position":"before","reference_uid":"a"`, `"position":"after"`},
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Inserted after a block": {
			Tool:       insertBlocks{docTarget: target, Position: _positionAfter, ReferenceBlockUID: "a", Content: "<p>x</p>"},
			FetchCalls: 1,
			Ops:        []string{`"position":"after","reference_uid":"a"`},
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Inserted below a block in a grid": {
			Tool:       insertBlocks{docTarget: target, Position: _positionBelow, ReferenceBlockUID: _stubMetricUID, Content: "<metrics>{}</metrics>"},
			FetchCalls: 1,
			Ops:        []string{`"kind":"insert","position":"below","reference_uid":"m"`},
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Error returned by Input.FetchBranch": {
			Tool:       insertBlocks{docTarget: target, Position: _positionEnd, Content: two},
			FetchErr:   assert.AnError,
			FetchCalls: 1,
			Err:        assert.AnError,
		},
		"Row after a row lands in its table": {
			Tool:       insertBlocks{docTarget: target, Position: _positionAfter, ReferenceBlockUID: "r1", Content: "<tr><td>db</td><td>Cy</td></tr>"},
			Root:       stubTableRoot("Ada"),
			Ops:        []string{`"kind":"replace","block_uid":"t"`},
			Check:      hasNewIDs(3),
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		// a row cannot sit below another in a grid's sense.
		"Row below a row": {
			Tool:       insertBlocks{docTarget: target, Position: _positionBelow, ReferenceBlockUID: "r1", Content: "<tr><td>db</td></tr>"},
			Root:       stubTableRoot("Ada"),
			FetchCalls: 1,
			Err:        assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			runBlockCase(t, c)
		})
	}
}

func Test_insertBlocks_insertOps(t *testing.T) {
	t.Parallel()

	blocks := []document.Block{
		{Type: document.BlockNodeParagraph, Attrs: document.Attributes{document.AttrUID: "x"}},
		{Type: document.BlockNodeParagraph, Attrs: document.Attributes{document.AttrUID: "y"}},
	}

	cc := map[string]struct {
		Position          position
		ReferenceBlockUID string
		Result            []string
	}{
		"Before a block": {Position: _positionBefore, ReferenceBlockUID: "r", Result: []string{"insert before r", "insert after x"}},
		"After a block":  {Position: _positionAfter, ReferenceBlockUID: "r", Result: []string{"insert after r", "insert after x"}},
		"At the start":   {Position: _positionStart, Result: []string{"prepend  ", "insert after x"}},
		"At the end":     {Position: _positionEnd, Result: []string{"append  ", "insert after x"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ops := insertBlocks{Position: c.Position, ReferenceBlockUID: c.ReferenceBlockUID}.insertOps(blocks)
			kinds := make([]string, 0, len(ops))

			for _, op := range ops {
				kinds = append(kinds, op.Kind+" "+string(op.Position)+" "+op.ReferenceUID)
			}

			assert.Equal(t, c.Result, kinds)
		})
	}
}

func Test_insertBlocks_findNestedInsert(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}
	doc := &document.Document{Content: stubTableRoot("Ada")}

	cc := map[string]struct {
		Position position
		UID      string
		Pos      markup.Position
		Found    bool
	}{
		"Before a row":         {Position: _positionBefore, UID: "r1", Pos: markup.PositionBefore, Found: true},
		"After a row":          {Position: _positionAfter, UID: "r1", Pos: markup.PositionAfter, Found: true},
		"Below a row":          {Position: _positionBelow, UID: "r1"},
		"Beside a whole block": {Position: _positionAfter, UID: "t"},
		"At the end":           {Position: _positionEnd},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			ib := insertBlocks{docTarget: target, Position: c.Position, ReferenceBlockUID: c.UID, Content: "<tr><td>x</td></tr>"}

			nw, found := ib.findNestedInsert(doc)
			assert.Equal(t, c.Found, found)

			if !found {
				return
			}

			assert.Equal(t, c.UID, nw.uid)
			assert.Equal(t, c.Pos, nw.pos)
			assert.Equal(t, ib.Content, nw.content)
		})
	}
}

func Test_replaceBlocks_Info(t *testing.T) {
	t.Parallel()

	info := replaceBlocks{}.Info()

	assert.Equal(t, Traits{Write: true, Overwrites: true}, info.Traits)

	assert.Equal(t, NameReplaceBlocks, info.Name)
	assert.Equal(t, []string{"document_id", "branch_id", "block_uid", "content"}, info.Required)
}

func Test_replaceBlocks_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tool replaceBlocks
		Err  error
	}{
		"Document id is required": {
			Tool: replaceBlocks{BlockUID: "a", Content: "<p>x</p>"},
			Err:  errors.New("document_id is required"),
		},
		"Block uid is required": {
			Tool: replaceBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, Content: "<p>x</p>"},
			Err:  errors.New("block_uid is required"),
		},
		"Content is required": {
			Tool: replaceBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "a"},
			Err:  errors.New("content is required"),
		},
		"Valid arguments": {
			Tool: replaceBlocks{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "a", Content: "<p>x</p>"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Tool.Validate())
		})
	}
}

func Test_replaceBlocks_Summary(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}

	type tcase struct {
		Input  *InputMock
		Tool   replaceBlocks
		Result string
		Err    error
	}

	cc := map[string]tcase{
		"Error returned by Input.AllowsDocumentRole": {
			Input: refuseEditor(stubDocumentInput()),
			Tool:  replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">x</p><p>y</p>`},
			Err:   assert.AnError,
		},
		"Successful summary": {
			Input:  stubDocumentInput(),
			Tool:   replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">x</p><p>y</p>`},
			Result: "Replace a block in Runbook with 2 blocks",
		},
		"Content that does not build": {
			Input: stubDocumentInput(),
			Tool:  replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="nope">x</p>`},
			Err:   assert.AnError,
		},
		"Error returned by Input.FetchBaseBlock": func() tcase {
			inp := stubDocumentInput()
			inp.FetchBaseBlockFunc = func(xid.ID, document.Block) (document.Block, error) { return document.Block{}, assert.AnError }

			return tcase{Input: inp, Tool: replaceBlocks{docTarget: target, BlockUID: "a", Content: "<p>x</p>"}, Err: assert.AnError}
		}(),
		"Block the document does not hold": {
			Input: stubDocumentInput(),
			Tool:  replaceBlocks{docTarget: target, BlockUID: "zzz", Content: "<p>x</p>"},
			Err:   fmt.Errorf("block %s: %w", "zzz", _errUnknownBlock),
		},
		"Error returned by Input.FetchBranch": {
			Input: &InputMock{
				FetchBranchFunc: func(xid.ID, xid.ID) (*document.Document, error) { return nil, assert.AnError },
			},
			Tool: replaceBlocks{docTarget: target, BlockUID: "a", Content: "<p>x</p>"},
			Err:  assert.AnError,
		},
		// the user is not asked to approve a write that is then refused.
		"Grid refused": {
			Input: &InputMock{
				FetchBranchFunc: func(documentID, branchID xid.ID) (*document.Document, error) {
					doc := stubBranchDocument(documentID, "org", branchID, document.DefaultBranch)
					doc.Content = stubSimulationRoot()

					return doc, nil
				},
			},
			Tool: replaceBlocks{docTarget: target, BlockUID: "g", Content: `<grid id="g"><metrics id="m">{}</metrics></grid>`},
			Err:  _errGridReplaced,
		},
		"Cell of a table": {
			Input:  stubTableInput(),
			Tool:   replaceBlocks{docTarget: target, BlockUID: "c1", Content: "<td>Bo</td>"},
			Result: "Replace a block in Runbook",
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := c.Tool.Summary(c.Input)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Input.FetchBranchCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, ActionSummary{
				Tool:         NameReplaceBlocks,
				DocumentID:   _testDocID,
				DocumentName: _stubDocumentName,
				Summary:      c.Result,
			}, got)
		})
	}
}

func Test_replaceBlocks_Exec(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}

	cc := map[string]blockCase{
		"Error returned by Input.FetchBranch": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: "<p>x</p>"},
			FetchErr:   assert.AnError,
			FetchCalls: 1,
			Err:        assert.AnError,
		},
		"Malformed content": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: "<p>x"},
			FetchCalls: 1,
			BaseCalls:  1,
			Err:        assert.AnError,
		},
		"Content holding no block": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: "  "},
			FetchCalls: 1,
			BaseCalls:  1,
			Err:        assert.AnError,
		},
		// the callout's paragraph stays where it is, so keeping its id
		// here would put it in the document twice.
		"Id of a block outside the one replaced": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="cp">x</p>`},
			FetchCalls: 1,
			BaseCalls:  1,
			Err:        assert.AnError,
		},
		"Error returned by Input.CheckDataSources": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">x</p>`},
			CheckErr:   assert.AnError,
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			Err:        assert.AnError,
		},
		"Error returned by Input.ApplyEdit": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">x</p>`},
			ApplyErr:   assert.AnError,
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
			Err:        assert.AnError,
		},
		"Text rewritten in place": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">new <b>words</b></p>`},
			Ops:        []string{`"kind":"replace","block_uid":"a","block":{"type":"paragraph","content":[{"type":"text","text":"new "},{"type":"text","text":"words","marks":[{"type":"bold"}]}]`},
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"One block becomes several": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">one</p><h2>two</h2>`},
			Ops:        []string{`"kind":"replace","block_uid":"a"`, `"kind":"insert","position":"after","reference_uid":"a"`},
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Nested block kept by its id": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "c", Content: `<callout id="c" icon="lucide:info"><p id="cp">inside</p><p>more</p></callout>`},
			Ops:        []string{`"kind":"replace","block_uid":"c","block":{"type":"calloutBlock","content":[{"type":"paragraph","content":[{"type":"text","text":"inside"}],"attrs":{"uid":"cp"}},{"type":"paragraph","content":[{"type":"text","text":"more"}]`},
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		// the metric's data arrived, and re-sending its preset does not
		// switch the simulation back on.
		"Metric keeps its simulation flag": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: _stubMetricUID, Content: `<metrics id="m">{"simulationPreset":"cpu_usage","width":"wide"}</metrics>`},
			Root:       stubSimulationRoot(),
			Ops:        []string{`"simulationActive":false`},
			FetchCalls: 1,
			LiveCalls:  1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		// a list cannot say whether a block sits beside or below another.
		"Grid refused": {
			Tool: replaceBlocks{docTarget: target, BlockUID: "g", Content: `<grid id="g"><metrics id="m">{}</metrics></grid>`},
			Root: document.RootBlock{Content: []document.Block{{
				Type:    document.BlockNodeBlockGrid,
				Attrs:   document.Attributes{document.AttrUID: "g"},
				Content: []document.Block{{Type: document.BlockNodeMetricBlock, Attrs: document.Attributes{document.AttrUID: "m"}}},
			}}},
			FetchCalls: 1,
			Err:        _errGridReplaced,
		},
		"Grid under its former name refused": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "g", Content: `<grid id="g"><metrics id="m">{}</metrics></grid>`},
			Root:       stubSimulationRoot(),
			FetchCalls: 1,
			Err:        _errGridReplaced,
		},
		"Block the document does not hold": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "zzz", Content: "<p>x</p>"},
			FetchCalls: 1,
			Err:        fmt.Errorf("block %s: %w", "zzz", _errUnknownBlock),
		},
		"Error returned by Input.FetchBaseBlock": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">x</p>`},
			BaseErr:    assert.AnError,
			FetchCalls: 1,
			BaseCalls:  1,
			Err:        assert.AnError,
		},
		// the write is built from the base, so the realtime service can
		// tell the text the model changed from the text it kept.
		"Built from the block as the base holds it": {
			Tool: replaceBlocks{docTarget: target, BlockUID: "a", Content: `<p id="a">hello</p>`},
			Base: document.RootBlock{Content: []document.Block{{
				Type:    document.BlockNodeParagraph,
				Attrs:   document.Attributes{document.AttrUID: _stubContentUID},
				Content: []document.Block{{Type: document.BlockNodeText, Text: "before"}},
			}}},
			Ops:        []string{`"base":{"type":"paragraph","content":[{"type":"text","text":"before"}]`},
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Cell written alone lands in its table": {
			Tool:       replaceBlocks{docTarget: target, BlockUID: "c1", Content: "<td>Bo</td>"},
			Root:       stubTableRoot("Ada"),
			Ops:        []string{`"kind":"replace","block_uid":"t"`},
			Result:     blockIDsResult{BlockUIDs: []string{"c1"}},
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			runBlockCase(t, c)
		})
	}
}

func Test_replaceBlocks_buildReplacement(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}

	// live is the content after a person commented on the first
	// paragraph and the callout's paragraph, which the caller's base
	// does not show.
	live := stubContentRoot()
	live.Content[0].Attrs[document.AttrCommentID] = "k"
	live.Content[1].Content[0].Attrs[document.AttrCommentID] = "k"

	// edited is the content after a person typed into the first
	// paragraph, and deleted after a person removed it.
	edited := stubContentRoot()
	edited.Content[0].Content[0].Text = "hello world"
	deleted := stubContentRoot()
	deleted.Content = deleted.Content[1:]

	// grid holds a metric whose simulation switched off after the caller
	// read it as readGrid.
	grid := stubSimulationRoot()
	readGrid := stubSimulationRoot()
	readGrid.Content[0].Content[0].Attrs[document.AttrSimulationActive] = true

	cc := map[string]struct {
		Root        document.RootBlock
		Live        document.RootBlock
		Read        document.RootBlock
		UID         string
		Content     string
		BaseErr     error
		LiveErr     error
		LiveFetches int
		Comments    []bool
		Check       func(t *testing.T, blocks []document.Block)
		Err         error
	}{
		"Block the document does not hold": {UID: "zzz", Content: "<p>x</p>", Err: fmt.Errorf("block %s: %w", "zzz", _errUnknownBlock)},
		"Grid refused":                     {Root: grid, Read: readGrid, UID: "g", Content: "<p>x</p>", Err: _errGridReplaced},
		"Error returned by Input.FetchBaseBlock": {
			UID: "a", Content: "<p>x</p>", BaseErr: assert.AnError, Err: assert.AnError,
		},
		"Content that does not build": {UID: "a", Content: "<p>x", Err: assert.AnError},
		"Block kept in place built against the base": {
			Root:     live,
			UID:      "a",
			Content:  `<p id="a">x</p><p>y</p>`,
			Comments: []bool{false, false},
		},
		"Block after a new one built against the live block": {
			LiveFetches: 1,
			Root:        live,
			UID:         "a",
			Content:     `<h2>New</h2><p id="a">hello</p>`,
			Comments:    []bool{false, true},
		},
		"Block of another type built against the live block": {
			LiveFetches: 1,
			Root:        live,
			UID:         "a",
			Content:     `<h2 id="a">hello</h2>`,
			Comments:    []bool{true},
		},
		"Block a person changed refused when written whole": {
			LiveFetches: 1,
			Root:        edited,
			UID:         "a",
			Content:     `<h2>New</h2><p id="a">hello</p>`,
			Err:         _errChangedBlock,
		},
		"Block a person changed after the last store refused": {
			Live:        edited,
			UID:         "a",
			Content:     `<h2>New</h2><p id="a">hello</p>`,
			LiveFetches: 1,
			Err:         _errChangedBlock,
		},
		"Block a person deleted after the last store": {
			Live:        deleted,
			UID:         "a",
			Content:     `<h2>New</h2><p id="a">hello</p>`,
			LiveFetches: 1,
			Err:         fmt.Errorf("block %s: %w", "a", _errUnknownBlock),
		},
		"Error returned by Input.FetchLiveBranch": {
			UID:         "a",
			Content:     `<h2>New</h2><p id="a">hello</p>`,
			LiveErr:     assert.AnError,
			LiveFetches: 1,
			Err:         assert.AnError,
		},
		"Block a person changed merged in place": {
			Root:     edited,
			UID:      "a",
			Content:  `<p id="a">hello there</p>`,
			Comments: []bool{false},
		},
		"Grid block built against the live block": {
			LiveFetches: 1,
			Root:        grid,
			Read:        readGrid,
			UID:         _stubMetricUID,
			Content:     markup.Render(grid.Content[0].Content),
			Check: func(t *testing.T, blocks []document.Block) {
				t.Helper()

				require.Len(t, blocks, 1)

				active, ok := blocks[0].Attrs.Value(document.AttrSimulationActive)
				assert.True(t, ok)
				assert.Equal(t, false, active)
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			root := c.Root
			if root.Content == nil {
				root = stubContentRoot()
			}

			// the base is what the caller read, before the person's
			// change.
			read := c.Read
			if read.Content == nil {
				read = stubContentRoot()
			}

			inp := &InputMock{
				FetchBaseBlockFunc: func(_ xid.ID, stored document.Block) (document.Block, error) {
					uid, hasUID := stored.UID()
					require.True(t, hasUID)

					base, found := read.FindByUID(uid)
					require.True(t, found)

					return base, c.BaseErr
				},
				FetchLiveBranchFunc: func(xid.ID, xid.ID) (*document.Document, error) {
					live := c.Live
					if live.Content == nil {
						live = root
					}

					return &document.Document{Content: live}, c.LiveErr
				},
			}

			rb := replaceBlocks{docTarget: target, BlockUID: c.UID, Content: c.Content}

			gotBase, blocks, err := rb.buildReplacement(inp, &document.Document{Content: root})
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, inp.FetchLiveBranchCalls(), c.LiveFetches)

			if err != nil {
				return
			}

			want, found := read.FindByUID(c.UID)
			require.True(t, found)
			assert.Equal(t, want, gotBase)

			if c.Check != nil {
				c.Check(t, blocks)

				return
			}

			require.Len(t, blocks, len(c.Comments))

			for i, commented := range c.Comments {
				_, ok := blocks[i].Attrs.Value(document.AttrCommentID)
				assert.Equal(t, commented, ok, i)
			}
		})
	}
}

func Test_inGrid(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		UID    string
		Result bool
	}{
		"Block inside a grid":          {UID: _stubMetricUID, Result: true},
		"Grid itself":                  {UID: "g"},
		"Block the root does not hold": {UID: "zzz"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			nested := []document.Block{{Type: document.BlockNodeCalloutBlock, Content: stubSimulationRoot().Content}}
			assert.Equal(t, c.Result, inGrid(nested, c.UID))
		})
	}
}

func Test_deleteBlock_Info(t *testing.T) {
	t.Parallel()

	info := deleteBlock{}.Info()

	// a delete stays outside any "approve all" answer.
	assert.Equal(t, Traits{Write: true, Destructive: true}, info.Traits)

	assert.Equal(t, NameDeleteBlock, info.Name)
	assert.Contains(t, info.Description, "cannot be restored")
	assert.Equal(t, []string{"document_id", "branch_id", "block_uid"}, info.Required)
}

func Test_deleteBlock_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tool deleteBlock
		Err  error
	}{
		"Document id is required": {
			Tool: deleteBlock{BlockUID: "b"},
			Err:  errors.New("document_id is required"),
		},
		"Block uid is required": {
			Tool: deleteBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID},
			Err:  errors.New("block_uid is required"),
		},
		"Valid arguments": {
			Tool: deleteBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "b"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Tool.Validate())
		})
	}
}

func Test_deleteBlock_Summary(t *testing.T) {
	t.Parallel()

	tool := deleteBlock{DocumentID: _testDocID, BranchID: _stubBranchID, BlockUID: "a"}

	cc := map[string]struct {
		Input  *InputMock
		Tool   deleteBlock
		Result ActionSummary
		Err    error
	}{
		"Error returned by Input.AllowsDocumentRole": {
			Input: refuseEditor(stubDocumentInput()),
			Tool:  tool,
			Err:   assert.AnError,
		},
		"Successful summary": {
			Input: stubDocumentInput(),
			Tool:  tool,
			Result: ActionSummary{
				Tool:         NameDeleteBlock,
				DocumentID:   _testDocID,
				DocumentName: _stubDocumentName,
				Summary:      "Delete a block in Runbook on branch draft",
			},
		},
		"Error returned by Input.FetchBranch": {
			Input: &InputMock{
				FetchBranchFunc: func(xid.ID, xid.ID) (*document.Document, error) { return nil, assert.AnError },
			},
			Tool: tool,
			Err:  assert.AnError,
		},
		"Row of a table": {
			Input: stubTableInput(),
			Tool:  deleteBlock{DocumentID: _testDocID, BranchID: _stubBranchID, BlockUID: "r1"},
			Result: ActionSummary{
				Tool:         NameDeleteBlock,
				DocumentID:   _testDocID,
				DocumentName: _stubDocumentName,
				Summary:      "Delete a block in Runbook on branch draft",
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			got, err := c.Tool.Summary(c.Input)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Input.FetchBranchCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_deleteBlock_Exec(t *testing.T) {
	t.Parallel()

	tool := deleteBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "a"}

	// a table left without rows is refused.
	headerOnly := stubTableRoot("Ada")
	headerOnly.Content[0].Content = headerOnly.Content[0].Content[:1]

	cc := map[string]blockCase{
		"Error returned by Input.ApplyEdit": {
			Tool:       tool,
			FetchCalls: 1,
			ApplyErr:   assert.AnError,
			ApplyCalls: 1,
			Err:        assert.AnError,
		},
		"Deleted": {
			Tool:       tool,
			FetchCalls: 1,
			Ops:        []string{`"kind":"delete","block_uid":"a"`},
			Result:     deleteBlockResult{Deleted: "a"},
			ApplyCalls: 1,
		},
		"Error returned by Input.FetchBranch": {
			Tool:       tool,
			FetchErr:   assert.AnError,
			FetchCalls: 1,
			Err:        assert.AnError,
		},
		"Row deleted from its table": {
			Tool:       deleteBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "r1"},
			Root:       stubTableRoot("Ada"),
			Ops:        []string{`"kind":"replace","block_uid":"t"`},
			Result:     deleteBlockResult{Deleted: "r1"},
			FetchCalls: 1,
			BaseCalls:  1,
			CheckCalls: 1,
			ApplyCalls: 1,
		},
		"Row the table needs": {
			Tool:       deleteBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "r0"},
			Root:       headerOnly,
			FetchCalls: 1,
			BaseCalls:  1,
			Err:        assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			runBlockCase(t, c)
		})
	}
}

func Test_moveBlock_Info(t *testing.T) {
	t.Parallel()

	info := moveBlock{}.Info()

	assert.Equal(t, Traits{Write: true}, info.Traits)

	assert.Equal(t, NameMoveBlock, info.Name)
	assert.Contains(t, info.Description, "keeps its id")
	assert.Contains(t, info.Properties, "layout")
	assert.Equal(t, []string{"document_id", "branch_id", "block_uid", "position", "reference_block_uid"}, info.Required)
}

func Test_moveBlock_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Tool moveBlock
		Err  error
	}{
		"Document id is required": {
			Tool: moveBlock{BlockUID: "b", Position: _positionAfter, ReferenceBlockUID: "r"},
			Err:  errors.New("document_id is required"),
		},
		"Block uid is required": {
			Tool: moveBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, Position: _positionAfter, ReferenceBlockUID: "r"},
			Err:  errors.New("block_uid is required"),
		},
		"Position is required": {
			Tool: moveBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "b", ReferenceBlockUID: "r"},
			Err:  errors.New("position is required"),
		},
		"Reference block uid is required": {
			Tool: moveBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "b", Position: _positionAfter},
			Err:  errors.New("reference_block_uid is required"),
		},
		// a block cannot be moved relative to itself.
		"Reference block uid naming the block": {
			Tool: moveBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "b", Position: _positionAfter, ReferenceBlockUID: "b"},
			Err:  errors.New("reference_block_uid must differ from block_uid"),
		},
		// a move lands beside a block, never at an end of the document.
		"Position at an end of the document": {
			Tool: moveBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "b", Position: _positionEnd, ReferenceBlockUID: "r"},
			Err:  errors.New(`position must be "before", "after", "above" or "below" for a move, got "end"`),
		},
		"Valid arguments": {
			Tool: moveBlock{DocumentID: _testDocID, BranchID: _stubMainBranchID, BlockUID: "b", Position: _positionAfter, ReferenceBlockUID: "r"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Tool.Validate())
		})
	}
}

func Test_moveBlock_Summary(t *testing.T) {
	t.Parallel()

	tool := moveBlock{
		DocumentID: _testDocID, BranchID: _stubMainBranchID,
		BlockUID:          "a",
		Position:          _positionAfter,
		ReferenceBlockUID: "c",
	}

	cc := map[string]struct {
		Input  *InputMock
		Layout layout
		Result ActionSummary
		Err    error
	}{
		"Error returned by Input.AllowsDocumentRole": {
			Input: refuseEditor(stubDocumentInput()),
			Err:   assert.AnError,
		},
		"Successful summary": {
			Input: stubDocumentInput(),
			Result: ActionSummary{
				Tool:         NameMoveBlock,
				DocumentID:   _testDocID,
				DocumentName: _stubDocumentName,
				Summary:      "Move a block after another block in Runbook",
			},
		},
		"Successful summary of a stacked move": {
			Input:  stubDocumentInput(),
			Layout: _layoutStacked,
			Result: ActionSummary{
				Tool:         NameMoveBlock,
				DocumentID:   _testDocID,
				DocumentName: _stubDocumentName,
				Summary:      "Move a block after another block in Runbook on narrow pages",
			},
		},
		"Error returned by Input.FetchBranch": {
			Input: &InputMock{
				FetchBranchFunc: func(xid.ID, xid.ID) (*document.Document, error) { return nil, assert.AnError },
			},
			Err: assert.AnError,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			tool := tool
			tool.Layout = c.Layout

			got, err := tool.Summary(c.Input)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, c.Input.FetchBranchCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, got)
		})
	}
}

func Test_moveBlock_Exec(t *testing.T) {
	t.Parallel()

	tool := func(uid string, pos position) moveBlock {
		return moveBlock{
			DocumentID: _testDocID, BranchID: _stubMainBranchID,
			BlockUID:          uid,
			Position:          pos,
			ReferenceBlockUID: "c",
		}
	}

	cc := map[string]blockCase{
		"Error returned by Input.ApplyEdit": {
			Tool:       tool("a", _positionAfter),
			ApplyErr:   assert.AnError,
			ApplyCalls: 1,
			Err:        assert.AnError,
		},
		"Moved before": {
			Tool:       tool("a", _positionBefore),
			Result:     blockIDsResult{BlockUIDs: []string{"a"}},
			Ops:        []string{`"kind":"move","position":"before","reference_uid":"c","block_uid":"a"`},
			ApplyCalls: 1,
		},
		"Moved after": {
			Tool:       tool("a", _positionAfter),
			Result:     blockIDsResult{BlockUIDs: []string{"a"}},
			Ops:        []string{`"kind":"move","position":"after","reference_uid":"c","block_uid":"a"`},
			ApplyCalls: 1,
		},
		"Moved above": {
			Tool:       tool("a", _positionAbove),
			Result:     blockIDsResult{BlockUIDs: []string{"a"}},
			Ops:        []string{`"kind":"move","position":"above","reference_uid":"c","block_uid":"a"`},
			ApplyCalls: 1,
		},
		"Moved in the stacked layout": {
			Tool: moveBlock{
				DocumentID: _testDocID, BranchID: _stubMainBranchID,
				BlockUID:          "a",
				Position:          _positionBefore,
				ReferenceBlockUID: "c",
				Layout:            _layoutStacked,
			},
			Result:     blockIDsResult{BlockUIDs: []string{"a"}},
			Ops:        []string{`"kind":"move","position":"before","reference_uid":"c","block_uid":"a","layout":"stacked"`},
			ApplyCalls: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			runBlockCase(t, c)
		})
	}
}

// stubNestedRoot is content holding a table, a params, a titled pre, a
// split doc and a table without an id, so every kind of block a nested
// write meets is there.
func stubNestedRoot() document.RootBlock {
	block := func(typ document.BlockNodeType, uid string, children ...document.Block) document.Block {
		return document.Block{Type: typ, Attrs: document.Attributes{document.AttrUID: uid}, Content: children}
	}

	root := stubTableRoot("Ada")
	root.Content = append(root.Content,
		block(document.BlockNodeParamList, "pl", block(document.BlockNodeParamListItem, "pi")),
		block(document.BlockNodeTitledCodeBlock, "tc", block(document.BlockNodeCodeBlockTitle, "tct"), block(document.BlockNodeCodeBlock, "tcc")),
		block(document.BlockNodeSplitDoc, "sd", block(document.BlockNodeSplitDocLeft, "sl"), block(document.BlockNodeSplitDocRight, "sr")),
		document.Block{Type: document.BlockNodeTable, Content: []document.Block{block(document.BlockNodeTableRow, "nr")}},
	)

	return root
}

func Test_findNestedWrite(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}
	doc := &document.Document{Content: stubNestedRoot()}

	cc := map[string]struct {
		UID    string
		Holder string
	}{
		"Row":                          {UID: "r1", Holder: "t"},
		"Header cell":                  {UID: "h0", Holder: "t"},
		"Cell":                         {UID: "c1", Holder: "t"},
		"Param of params":              {UID: "pi", Holder: "pl"},
		"Block of its own":             {UID: "t"},
		"Title of a titled pre":        {UID: "tct"},
		"Side of a split doc":          {UID: "sr"},
		"Row of a table without an id": {UID: "nr"},
		"Unknown id":                   {UID: "zzz"},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			nw, found := findNestedWrite(target, doc, c.UID, "<td>x</td>", markup.PositionInstead)
			assert.Equal(t, c.Holder != "", found)

			if !found {
				return
			}

			assert.Equal(t, c.Holder, nw.holderUID)
			assert.Equal(t, c.UID, nw.uid)
			assert.Equal(t, "<td>x</td>", nw.content)
			assert.Equal(t, markup.PositionInstead, nw.pos)
			assert.Equal(t, target, nw.docTarget)
			assert.Same(t, doc, nw.doc)
		})
	}
}

func Test_nestedWrite_summary(t *testing.T) {
	t.Parallel()

	doc := stubBranchDocument(_testDocID, "org", _stubMainBranchID, document.DefaultBranch)
	doc.Content = stubTableRoot("Ada")

	cc := map[string]struct {
		Content string
		BaseErr error
		Err     error
	}{
		"Error returned by Input.FetchBaseBlock": {Content: "<td>Bo</td>", BaseErr: assert.AnError, Err: assert.AnError},
		"Content that builds":                    {Content: "<td>Bo</td>"},
		"Content that does not build":            {Content: "<td>Bo", Err: assert.AnError},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			nw, found := findNestedWrite(docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}, doc, "c1", c.Content, markup.PositionInstead)
			require.True(t, found)

			inp := &InputMock{
				FetchBaseBlockFunc: func(_ xid.ID, stored document.Block) (document.Block, error) {
					return stored, c.BaseErr
				},
			}

			got, err := nw.summary(inp, NameReplaceBlocks, "Replace a block in Runbook")
			testutil.AssertEqualError(t, c.Err, err)
			assert.Len(t, inp.FetchBaseBlockCalls(), 1)

			if err != nil {
				return
			}

			assert.Equal(t, ActionSummary{
				Tool:         NameReplaceBlocks,
				DocumentID:   _testDocID,
				DocumentName: _stubDocumentName,
				Summary:      "Replace a block in Runbook",
			}, got)
		})
	}
}

func Test_nestedWrite_exec(t *testing.T) {
	t.Parallel()

	target := docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}

	// base is the table as the caller read it, before Ada's cell changed.
	base := stubTableRoot("Ada Lovelace")

	cc := map[string]struct {
		UID        string
		Content    string
		Pos        markup.Position
		Base       document.RootBlock
		BaseErr    error
		CheckErr   error
		ApplyErr   error
		Result     any
		Check      func(t *testing.T, res any)
		Ops        []string
		Cells      map[string]string
		BaseCalls  int
		CheckCalls int
		ApplyCalls int
		Err        error
	}{
		"Error returned by Input.FetchBaseBlock": {
			UID: "c1", Content: "<td>Bo</td>", Pos: markup.PositionInstead,
			BaseErr: assert.AnError, BaseCalls: 1, Err: assert.AnError,
		},
		"Error returned by Input.CheckDataSources": {
			UID: "c1", Content: "<td>Bo</td>", Pos: markup.PositionInstead,
			CheckErr: assert.AnError, BaseCalls: 1, CheckCalls: 1, Err: assert.AnError,
		},
		"Error returned by Input.ApplyEdit": {
			UID: "c1", Content: "<td>Bo</td>", Pos: markup.PositionInstead,
			ApplyErr: assert.AnError, BaseCalls: 1, CheckCalls: 1, ApplyCalls: 1, Err: assert.AnError,
		},
		"Row before a row": {
			UID: "r1", Content: "<tr><td>db</td><td>Cy</td></tr>", Pos: markup.PositionBefore,
			Ops:       []string{`"kind":"replace","block_uid":"t","block":{"type":"table"`},
			Check:     hasNewIDs(3),
			BaseCalls: 1, CheckCalls: 1, ApplyCalls: 1,
		},
		"Cell replaced keeps its id": {
			UID: "c1", Content: "<td>Bo</td>", Pos: markup.PositionInstead,
			Result:    blockIDsResult{BlockUIDs: []string{"c1"}},
			BaseCalls: 1, CheckCalls: 1, ApplyCalls: 1,
		},
		"Built from the table as the base holds it": {
			UID: "c0", Content: "<td>web</td>", Pos: markup.PositionInstead,
			Base:      base,
			Cells:     map[string]string{"c0": "web", "c1": "Ada Lovelace"},
			Result:    blockIDsResult{BlockUIDs: []string{"c0"}},
			BaseCalls: 1, CheckCalls: 1, ApplyCalls: 1,
		},
		"Row rewritten keeping its cells returns every id": {
			UID: "r1", Content: `<tr id="r1"><td id="c0">web</td><td id="c1">Ada</td></tr>`, Pos: markup.PositionInstead,
			Result:    blockIDsResult{BlockUIDs: []string{"r1", "c0", "c1"}},
			BaseCalls: 1, CheckCalls: 1, ApplyCalls: 1,
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			nw, found := findNestedWrite(target, &document.Document{Content: stubTableRoot("Ada")}, c.UID, c.Content, c.Pos)
			require.True(t, found)

			inp := &InputMock{
				FetchBaseBlockFunc: func(_ xid.ID, stored document.Block) (document.Block, error) {
					if c.BaseErr != nil {
						return document.Block{}, c.BaseErr
					}

					if b, ok := c.Base.FindByUID("t"); ok {
						return b, nil
					}

					return stored, nil
				},
				CheckDataSourcesFunc: func([]document.Block) error { return c.CheckErr },
				ApplyEditFunc:        func(xid.ID, xid.ID, []edit.Operation) error { return c.ApplyErr },
			}

			res, err := nw.exec(inp)
			testutil.AssertEqualError(t, c.Err, err)

			assert.Len(t, inp.FetchBaseBlockCalls(), c.BaseCalls)
			assert.Len(t, inp.CheckDataSourcesCalls(), c.CheckCalls)
			assert.Len(t, inp.ApplyEditCalls(), c.ApplyCalls)

			if err != nil {
				return
			}

			if c.Check != nil {
				c.Check(t, res)
			} else {
				assert.Equal(t, c.Result, res)
			}

			require.Len(t, inp.ApplyEditCalls(), 1)

			ops := inp.ApplyEditCalls()[0].Ops
			require.Len(t, ops, 1)
			require.NotNil(t, ops[0].Block)

			raw, err := json.Marshal(ops)
			require.NoError(t, err)

			for _, want := range c.Ops {
				assert.Contains(t, string(raw), want)
			}

			// the write sends the table it built, and the base it built
			// it from.
			for uid, text := range c.Cells {
				cell, ok := ops[0].Block.FindByUID(uid)
				require.True(t, ok)
				assert.Contains(t, markup.Render([]document.Block{cell}), text)
			}

			if table, ok := c.Base.FindByUID("t"); ok {
				require.NotNil(t, ops[0].Base)
				assert.Equal(t, table, *ops[0].Base)
			}
		})
	}
}

func Test_nestedWrite_rebuildHolder(t *testing.T) {
	t.Parallel()

	stored := stubTableRoot("Ada")
	table, ok := stored.FindByUID("t")
	require.True(t, ok)

	cc := map[string]struct {
		Content string
		BaseErr error
		Text    string
		Written []string
		Err     error
	}{
		"Error returned by Input.FetchBaseBlock": {Content: "<td>Bo</td>", BaseErr: assert.AnError, Err: assert.AnError},
		"Content that does not build":            {Content: "<td>Bo", Err: assert.AnError},
		"Cell rebuilt into the table":            {Content: "<td>Bo</td>", Text: "Bo", Written: []string{"c1"}},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			nw, found := findNestedWrite(docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID}, &document.Document{Content: stored}, "c1", c.Content, markup.PositionInstead)
			require.True(t, found)

			inp := &InputMock{
				FetchBaseBlockFunc: func(_ xid.ID, stored document.Block) (document.Block, error) {
					return stored, c.BaseErr
				},
			}

			base, rebuilt, written, err := nw.rebuildHolder(inp)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, table, base)

			cell, ok := rebuilt.FindByUID("c1")
			require.True(t, ok)
			assert.Contains(t, markup.Render([]document.Block{cell}), c.Text)
			assert.Equal(t, c.Written, written)
		})
	}
}

func Test_insertAfterPrevious(t *testing.T) {
	t.Parallel()

	first := edit.Delete("x")

	cc := map[string]struct {
		Blocks []document.Block
		Result int
	}{
		"One block":      {Blocks: []document.Block{{Type: document.BlockNodeParagraph}}, Result: 1},
		"Several blocks": {Blocks: make([]document.Block, 3), Result: 3},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Len(t, insertAfterPrevious(first, c.Blocks), c.Result)
		})
	}
}

func Test_docTarget_Validate(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Target docTarget
		Err    error
	}{
		"Document id is required": {
			Target: docTarget{},
			Err:    errors.New("document_id is required"),
		},
		"Branch id is required": {
			Target: docTarget{DocumentID: _testDocID},
			Err:    errors.New("branch_id is required"),
		},
		"Valid target": {
			Target: docTarget{DocumentID: _testDocID, BranchID: _stubMainBranchID},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Target.Validate())
		})
	}
}

func Test_position_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Result position
		Err    error
	}{
		"Known position":   {Text: "before", Result: _positionBefore},
		"Grid position":    {Text: "below", Result: _positionBelow},
		"Unknown position": {Text: "sideways", Err: assert.AnError},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var p position

			err := p.UnmarshalText([]byte(c.Text))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, p)
		})
	}
}

func Test_layout_UnmarshalText(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Text   string
		Result layout
		Err    error
	}{
		"Wide layout":    {Text: "wide", Result: _layoutWide},
		"Stacked layout": {Text: "stacked", Result: _layoutStacked},
		"Unknown layout": {Text: "narrow", Err: errors.New(`layout must be "wide" or "stacked", got "narrow"`)},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var l layout

			err := l.UnmarshalText([]byte(c.Text))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, l)
		})
	}
}

func Test_position_relative(t *testing.T) {
	t.Parallel()

	cc := map[string]struct {
		Position position
		Result   bool
	}{
		"Before": {Position: _positionBefore, Result: true},
		"After":  {Position: _positionAfter, Result: true},
		"Above":  {Position: _positionAbove, Result: true},
		"Below":  {Position: _positionBelow, Result: true},
		"Start":  {Position: _positionStart},
		"End":    {Position: _positionEnd},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Position.relative())
		})
	}
}
