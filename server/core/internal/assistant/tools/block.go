package tools

import (
	"errors"
	"fmt"

	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/assistant/edit"
	"github.com/oxynote/oxynote/server/core/internal/assistant/markup"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/rs/xid"
)

const (
	// _positionBefore places ahead of the reference block.
	_positionBefore position = "before"

	// _positionAfter places behind the reference block.
	_positionAfter position = "after"

	// _positionAbove places above a reference block in a grid.
	_positionAbove position = "above"

	// _positionBelow places below a reference block in a grid.
	_positionBelow position = "below"

	// _positionStart places at the start of the document.
	_positionStart position = "start"

	// _positionEnd places at the end of the document.
	_positionEnd position = "end"
)

const (
	// _layoutWide places a block on the columns of its grid.
	_layoutWide layout = "wide"

	// _layoutStacked places a block in the one-column order narrow pages
	// show a grid in.
	_layoutStacked layout = "stacked"
)

// _contentDescription describes the XML a block write takes. Only
// insert_blocks carries it, and the others refer to it there.
var _contentDescription = "The blocks as XML, one element per block, with all text inside an element such as <p>.\n" +
	"- <p> holds text with inline marks. <h1> to <h3> hold plain text.\n" +
	"- <ul> and <ol start> hold <li>, and <tasks> holds <task checked>. An entry holds its text, then any blocks nested under it.\n" +
	"- <blockquote> and <callout icon> hold blocks. A callout's icon takes the ids create_document's icon does.\n" +
	"- <table> holds <tr> of <td>, the first <tr> its header. A cell holds text or <p> lines. align (center|right) on a header cell aligns its column.\n" +
	"- <pre language> holds raw code. It takes a title only in a split_doc's <right>.\n" +
	"- <mermaid> holds raw source. Mermaid ends a gantt task name or timeline period at its first colon, so write a colon inside one as #58;, never as &#58;.\n" +
	"- <hr/>, <img src alt title width/> and <figma src width height/> are empty.\n" +
	"- <grid> sits at the top level and holds <metrics> (a chart) and <logs> in the order the grid shows them, each a JSON object of attributes. A row fits 3 compact, 2 standard or 1 wide, never a standard beside a compact. Fill every row. A tall block spans two rows, and the blocks after it fill the space beside it. get_document shows three read-only attributes on each block: row and column, counted from 0 on 24 columns, and stack, its place in the one-column order of narrow pages. A <grid> holds no text, so text about the charts, when there is some, goes in a block before it.\n" +
	"- <split_doc inversed> holds <left> then <right>. <left> has an <h1>, then <p>, lists or <callout>, then any <params header> of <param name type>description</param>. " +
	"<right> holds a titled <pre>, a <metrics> or a <mermaid>.\n" +
	"Inline text takes <b>, <i>, <u>, <s>, <code> and <a href>. " +
	"Outside <pre>, <mermaid>, <metrics> and <logs>, write & as &amp; and < as &lt;. " +
	"Inside them content is raw, but raw content with no < at all is decoded as escaped text, so write a literal &lt; there as &amp;lt;.\n" +
	"A metric block's attributes: " + markup.MetricReference() + ".\n" +
	"A log block's attributes: " + markup.LogReference() + "."

// _gridPositionDescription says what the positions mean beside a block in
// a grid. insert_blocks and move_block share it.
var _gridPositionDescription = "above and below need a reference block in a <grid>, where before and after are its left and right."

// _errChangedBlock is what replace_blocks reports when it would write a
// block whole that changed since the caller read it.
var _errChangedBlock = errors.New("this write replaces a block whole, and someone changed it since your last get_document; call get_document for the branch, then send the write again built on what it returns")

// _errGridReplaced is what replace_blocks reports for a grid. A list of
// blocks cannot say whether a block sits beside or below another, so a
// grid changes one block at a time. The message names the tools that do.
var _errGridReplaced = errors.New("a <grid> is not replaced whole; change one of its blocks with replace_blocks on that block, add one with insert_blocks, move one with move_block or remove one with delete_block")

// insertBlocks places new blocks in a document: beside a referenced
// block, or at either end of the document.
type insertBlocks struct {
	docTarget

	// ReferenceBlockUID is the block the insertion is positioned
	// against. Required for before, after, above and below, and refused
	// otherwise.
	ReferenceBlockUID string `json:"reference_block_uid"`

	// Position is where the blocks land.
	Position position `json:"position"`

	// Content is the blocks, as markup.
	Content string `json:"content"`
}

// Info returns the tool's model-facing description.
func (insertBlocks) Info() Info {
	return Info{
		Name:        NameInsertBlocks,
		Traits:      Traits{Write: true},
		Description: "Insert new blocks, written as XML, at a document's start or end or beside the block reference_block_uid names. Returns the ids of the written blocks, in the order of the XML. Every element is a new block, so leave out id, and use replace_blocks to change existing ones. A <metrics> or <logs> goes in a <grid>, beside one of its blocks or as a new grid. A block not allowed where it lands is refused, naming what that place takes.",
		Properties: map[string]any{
			"document_id":         map[string]any{"type": "string", "description": _documentIDDescription},
			"branch_id":           map[string]any{"type": "string", "description": _writeBranchIDDescription},
			"reference_block_uid": map[string]any{"type": "string", "description": "The id of the block to insert beside. Give it with before, after, above and below, and leave it out with start and end."},
			"position": map[string]any{
				"type":        "string",
				"enum":        []string{string(_positionBefore), string(_positionAfter), string(_positionAbove), string(_positionBelow), string(_positionStart), string(_positionEnd)},
				"description": "Where the blocks land. before, after, above and below are taken against the reference block, and start and end against the whole document. " + _gridPositionDescription,
			},
			"content": map[string]any{"type": "string", "description": _contentDescription},
		},
		Required: []string{"document_id", "branch_id", "position", "content"},
	}
}

// Validate checks the arguments are complete and consistent.
func (ib insertBlocks) Validate() error {
	if err := ib.docTarget.Validate(); err != nil {
		return err
	}

	if ib.Position == "" {
		return errRequired("position")
	}

	if ib.Position.relative() && ib.ReferenceBlockUID == "" {
		return errRequired("reference_block_uid")
	}

	if !ib.Position.relative() && ib.ReferenceBlockUID != "" {
		return errors.New("reference_block_uid applies to before, after, above and below only; use one of them, or leave it out")
	}

	if ib.Content == "" {
		return errRequired("content")
	}

	return nil
}

// Summary describes the insertion the model wants to make.
func (ib insertBlocks) Summary(inp DescribeInput) (ActionSummary, error) {
	doc, err := inp.FetchBranch(ib.DocumentID, ib.BranchID)
	if err != nil {
		return ActionSummary{}, fmt.Errorf("fetching document: %w", err)
	}

	if err = inp.AllowsDocumentRole(doc.ID, access.RoleEditor); err != nil {
		return ActionSummary{}, err
	}

	if nw, ok := ib.findNestedInsert(doc); ok {
		return nw.summary(inp, NameInsertBlocks, fmt.Sprintf("Insert content %s a block in %s", ib.Position, doc.Title()))
	}

	blocks, err := markup.Build(ib.Content, document.Block{})
	if err != nil {
		return ActionSummary{}, err
	}

	var summary string

	switch what := countPhrase(len(blocks), "block"); ib.Position {
	case _positionStart:
		summary = fmt.Sprintf("Insert %s at the start of %s", what, doc.Title())
	case _positionEnd:
		summary = fmt.Sprintf("Insert %s at the end of %s", what, doc.Title())
	default:
		summary = fmt.Sprintf("Insert %s %s a block in %s", what, ib.Position, doc.Title())
	}

	return ActionSummary{
		Tool:         NameInsertBlocks,
		DocumentID:   doc.ID,
		DocumentName: doc.DocumentName,
		Summary:      summary,
	}, nil
}

// Exec builds the blocks and inserts them in one batch.
func (ib insertBlocks) Exec(inp Input) (any, error) {
	doc, err := inp.FetchBranch(ib.DocumentID, ib.BranchID)
	if err != nil {
		return nil, fmt.Errorf("fetching document: %w", err)
	}

	if nw, ok := ib.findNestedInsert(doc); ok {
		return nw.exec(inp)
	}

	// the zero block gives no id a block to keep, so every element is new.
	blocks, err := markup.Build(ib.Content, document.Block{})
	if err != nil {
		return nil, err
	}

	if err := inp.CheckDataSources(blocks); err != nil {
		return nil, err
	}

	if err := inp.ApplyEdit(ib.DocumentID, ib.BranchID, ib.insertOps(blocks)); err != nil {
		return nil, err
	}

	return blockIDsResult{BlockUIDs: markup.IDs(blocks)}, nil
}

// findNestedInsert returns the write that inserts beside a table row or
// cell, or a param. It reports false for any other reference, and for a
// position other than before or after.
func (ib insertBlocks) findNestedInsert(doc *document.Document) (nestedWrite, bool) {
	var pos markup.Position

	switch ib.Position {
	case _positionBefore:
		pos = markup.PositionBefore
	case _positionAfter:
		pos = markup.PositionAfter
	default:
		return nestedWrite{}, false
	}

	return findNestedWrite(ib.docTarget, doc, ib.ReferenceBlockUID, ib.Content, pos)
}

// insertOps returns the operations that insert blocks, at least one, at
// the position, in order: the first lands at the position and each next
// one after the one before it.
func (ib insertBlocks) insertOps(blocks []document.Block) []edit.Operation {
	first := edit.Append(blocks[0])

	switch {
	case ib.Position.relative():
		first = edit.Insert(edit.Position(ib.Position), ib.ReferenceBlockUID, blocks[0])
	case ib.Position == _positionStart:
		first = edit.Prepend(blocks[0])
	default:
	}

	return insertAfterPrevious(first, blocks)
}

// replaceBlocks swaps one block for the blocks markup describes.
type replaceBlocks struct {
	docTarget

	// BlockUID is the block being replaced. Required.
	BlockUID string `json:"block_uid"`

	// Content is what takes its place, as markup.
	Content string `json:"content"`
}

// Info returns the tool's model-facing description.
func (replaceBlocks) Info() Info {
	return Info{
		Name:        NameReplaceBlocks,
		Traits:      Traits{Write: true, Overwrites: true},
		Description: "Replace one block with the blocks in content, in the XML insert_blocks describes. Returns the ids of the written blocks, in the order of the XML. Start from the block's current XML: read it with get_document, with block_uid to narrow the read, or reuse what you wrote since your last get_document of the branch, matched to the ids the write returned. Then edit it and send it back. Keep the id of every element that stays, so it keeps its comments, hooks and files, and unchanged content stays as stored. An element without an id is new. An id from outside the replaced block is refused, and so is a <grid>.",
		Properties: map[string]any{
			"document_id": map[string]any{"type": "string", "description": _documentIDDescription},
			"branch_id":   map[string]any{"type": "string", "description": _writeBranchIDDescription},
			"block_uid":   map[string]any{"type": "string", "description": "The id of the block being replaced."},
			"content":     map[string]any{"type": "string", "description": "The blocks that take its place, in the XML insert_blocks describes."},
		},
		Required: []string{"document_id", "branch_id", "block_uid", "content"},
	}
}

// Validate checks the arguments are complete.
func (rb replaceBlocks) Validate() error {
	if err := rb.docTarget.Validate(); err != nil {
		return err
	}

	if rb.BlockUID == "" {
		return errRequired("block_uid")
	}

	if rb.Content == "" {
		return errRequired("content")
	}

	return nil
}

// Summary describes the replacement the model wants to make.
func (rb replaceBlocks) Summary(inp DescribeInput) (ActionSummary, error) {
	doc, err := inp.FetchBranch(rb.DocumentID, rb.BranchID)
	if err != nil {
		return ActionSummary{}, fmt.Errorf("fetching document: %w", err)
	}

	if err = inp.AllowsDocumentRole(doc.ID, access.RoleEditor); err != nil {
		return ActionSummary{}, err
	}

	if nw, ok := findNestedWrite(rb.docTarget, doc, rb.BlockUID, rb.Content, markup.PositionInstead); ok {
		return nw.summary(inp, NameReplaceBlocks, "Replace a block in "+doc.Title())
	}

	_, blocks, err := rb.buildReplacement(inp, doc)
	if err != nil {
		return ActionSummary{}, err
	}

	return ActionSummary{
		Tool:         NameReplaceBlocks,
		DocumentID:   doc.ID,
		DocumentName: doc.DocumentName,
		Summary:      fmt.Sprintf("Replace a block in %s with %s", doc.Title(), countPhrase(len(blocks), "block")),
	}, nil
}

// Exec builds the replacement and writes it where the block was.
func (rb replaceBlocks) Exec(inp Input) (any, error) {
	doc, err := inp.FetchBranch(rb.DocumentID, rb.BranchID)
	if err != nil {
		return nil, fmt.Errorf("fetching document: %w", err)
	}

	if nw, ok := findNestedWrite(rb.docTarget, doc, rb.BlockUID, rb.Content, markup.PositionInstead); ok {
		return nw.exec(inp)
	}

	base, blocks, err := rb.buildReplacement(inp, doc)
	if err != nil {
		return nil, err
	}

	if err := inp.CheckDataSources(blocks); err != nil {
		return nil, err
	}

	if err := inp.ApplyEdit(rb.DocumentID, rb.BranchID, insertAfterPrevious(edit.Replace(rb.BlockUID, blocks[0], base), blocks)); err != nil {
		return nil, err
	}

	return blockIDsResult{BlockUIDs: markup.IDs(blocks)}, nil
}

// buildReplacement returns the replaced block as the caller's base holds
// it, and the blocks content builds against it. Summary and Exec both
// build this way, so the user is not asked to approve a write that is
// then refused.
func (rb replaceBlocks) buildReplacement(inp DescribeInput, doc *document.Document) (document.Block, []document.Block, error) {
	target, ok := doc.Content.FindByUID(rb.BlockUID)
	if !ok {
		return document.Block{}, nil, fmt.Errorf("block %s: %w", rb.BlockUID, _errUnknownBlock)
	}

	if target.Type.IsGrid() {
		return document.Block{}, nil, _errGridReplaced
	}

	base, err := inp.FetchBaseBlock(rb.BranchID, target)
	if err != nil {
		return document.Block{}, nil, err
	}

	// only the replaced block's ids can be kept. Another block stays
	// where it is, so keeping its id would put it in the document twice.
	blocks, err := markup.Build(rb.Content, base)
	if err != nil {
		return document.Block{}, nil, err
	}

	// the realtime service merges only a block that keeps its id and
	// type outside a grid. It writes any other block whole, so the write
	// is refused when a person changed the block since the caller's read,
	// up to their latest keystroke. Otherwise the kept parts come from the
	// live block, with the state the markup does not show.
	if uid, hasUID := blocks[0].UID(); !hasUID || uid != rb.BlockUID || blocks[0].Type != target.Type || inGrid(doc.Content.Content, rb.BlockUID) {
		live, err := inp.FetchLiveBranch(rb.DocumentID, rb.BranchID)
		if err != nil {
			return document.Block{}, nil, err
		}

		if target, ok = live.Content.FindByUID(rb.BlockUID); !ok {
			return document.Block{}, nil, fmt.Errorf("block %s: %w", rb.BlockUID, _errUnknownBlock)
		}

		if markup.Render([]document.Block{base}) != markup.Render([]document.Block{target}) {
			return document.Block{}, nil, _errChangedBlock
		}

		if blocks, err = markup.Build(rb.Content, target); err != nil {
			// NOCOV: base and target render the same, so the markup builds against both.
			return document.Block{}, nil, err
		}
	}

	return base, blocks, nil
}

// inGrid reports whether uid names a block inside a grid among blocks.
func inGrid(blocks []document.Block, uid string) bool {
	for _, b := range blocks {
		if b.Type.IsGrid() && (document.RootBlock{Content: b.Content}).HasBlock(uid) {
			return true
		}

		if inGrid(b.Content, uid) {
			return true
		}
	}

	return false
}

// deleteBlock removes a block from a document.
type deleteBlock struct {
	docTarget

	// BlockUID is the block being removed. Required.
	BlockUID string `json:"block_uid"`
}

// Info returns the tool's model-facing description.
func (deleteBlock) Info() Info {
	return Info{
		Name:        NameDeleteBlock,
		Traits:      Traits{Write: true, Destructive: true},
		Description: "Delete one block by id, with everything nested inside it. Returns {deleted: id}. Its comments, hooks and files go with it and cannot be restored. So to reorder blocks, use move_block instead, and to give a block new content, use replace_blocks.",
		Properties: map[string]any{
			"document_id": map[string]any{"type": "string", "description": _documentIDDescription},
			"branch_id":   map[string]any{"type": "string", "description": _writeBranchIDDescription},
			"block_uid":   map[string]any{"type": "string", "description": "The id of the block to delete."},
		},
		Required: []string{"document_id", "branch_id", "block_uid"},
	}
}

// Validate checks the arguments are complete.
func (db deleteBlock) Validate() error {
	if err := db.docTarget.Validate(); err != nil {
		return err
	}

	if db.BlockUID == "" {
		return errRequired("block_uid")
	}

	return nil
}

// Summary describes the deletion the model wants to make.
func (db deleteBlock) Summary(inp DescribeInput) (ActionSummary, error) {
	doc, err := inp.FetchBranch(db.DocumentID, db.BranchID)
	if err != nil {
		return ActionSummary{}, fmt.Errorf("fetching document: %w", err)
	}

	if err = inp.AllowsDocumentRole(doc.ID, access.RoleEditor); err != nil {
		return ActionSummary{}, err
	}

	if nw, ok := findNestedWrite(db.docTarget, doc, db.BlockUID, "", markup.PositionInstead); ok {
		return nw.summary(inp, NameDeleteBlock, "Delete a block in "+doc.Title())
	}

	return ActionSummary{
		Tool:         NameDeleteBlock,
		DocumentID:   doc.ID,
		DocumentName: doc.DocumentName,
		Summary:      "Delete a block in " + doc.Title(),
	}, nil
}

// Exec removes the block.
func (db deleteBlock) Exec(inp Input) (any, error) {
	doc, err := inp.FetchBranch(db.DocumentID, db.BranchID)
	if err != nil {
		return nil, fmt.Errorf("fetching document: %w", err)
	}

	if nw, ok := findNestedWrite(db.docTarget, doc, db.BlockUID, "", markup.PositionInstead); ok {
		if _, err := nw.exec(inp); err != nil {
			return nil, err
		}

		return deleteBlockResult{Deleted: db.BlockUID}, nil
	}

	if err := inp.ApplyEdit(db.DocumentID, db.BranchID, []edit.Operation{edit.Delete(db.BlockUID)}); err != nil {
		return nil, err
	}

	return deleteBlockResult{Deleted: db.BlockUID}, nil
}

// deleteBlockResult is what delete_block returns.
type deleteBlockResult struct {
	// Deleted is the uid of the block that was removed.
	Deleted string `json:"deleted"`
}

// moveBlock repositions an existing block within a document.
type moveBlock struct {
	docTarget

	// BlockUID is the block being moved. Required.
	BlockUID string `json:"block_uid"`

	// Position is the side of the reference block the move lands on.
	Position position `json:"position"`

	// ReferenceBlockUID is the block the move is positioned against.
	// Required.
	ReferenceBlockUID string `json:"reference_block_uid"`

	// Layout is the grid layout the move changes. Wide when left out.
	Layout layout `json:"layout"`
}

// Info returns the tool's model-facing description.
func (moveBlock) Info() Info {
	return Info{
		Name:        NameMoveBlock,
		Traits:      Traits{Write: true},
		Description: "Move a block beside another block of the same document. It keeps its id and nested content, and with them its comments, hooks and files, which a delete and insert would lose. A block not allowed where it lands is refused.",
		Properties: map[string]any{
			"document_id": map[string]any{"type": "string", "description": _documentIDDescription},
			"branch_id":   map[string]any{"type": "string", "description": _writeBranchIDDescription},
			"block_uid":   map[string]any{"type": "string", "description": "The id of the block to move."},
			"position": map[string]any{
				"type":        "string",
				"enum":        []string{string(_positionBefore), string(_positionAfter), string(_positionAbove), string(_positionBelow)},
				"description": "Which side of the reference block it lands on. " + _gridPositionDescription,
			},
			"reference_block_uid": map[string]any{"type": "string", "description": "The id of the block it lands beside."},
			"layout": map[string]any{
				"type":        "string",
				"enum":        []string{string(_layoutWide), string(_layoutStacked)},
				"default":     string(_layoutWide),
				"description": "Which layout of a <grid> the move changes. wide moves the block on the columns, and narrow pages follow until a stacked move gives them their own one-column order. stacked moves it only in that order, where above means before and below means after.",
			},
		},
		Required: []string{"document_id", "branch_id", "block_uid", "position", "reference_block_uid"},
	}
}

// Validate checks the arguments are complete.
func (mb moveBlock) Validate() error {
	if err := mb.docTarget.Validate(); err != nil {
		return err
	}

	if mb.BlockUID == "" {
		return errRequired("block_uid")
	}

	if mb.Position == "" {
		return errRequired("position")
	}

	if mb.ReferenceBlockUID == "" {
		return errRequired("reference_block_uid")
	}

	if mb.ReferenceBlockUID == mb.BlockUID {
		return errors.New("reference_block_uid must differ from block_uid")
	}

	if !mb.Position.relative() {
		return fmt.Errorf("position must be %q, %q, %q or %q for a move, got %q", _positionBefore, _positionAfter, _positionAbove, _positionBelow, mb.Position)
	}

	return nil
}

// Summary describes the move the model wants to make.
func (mb moveBlock) Summary(inp DescribeInput) (ActionSummary, error) {
	doc, err := inp.FetchBranch(mb.DocumentID, mb.BranchID)
	if err != nil {
		return ActionSummary{}, fmt.Errorf("fetching document: %w", err)
	}

	if err = inp.AllowsDocumentRole(doc.ID, access.RoleEditor); err != nil {
		return ActionSummary{}, err
	}

	summary := fmt.Sprintf("Move a block %s another block in %s", mb.Position, doc.Title())
	if mb.Layout == _layoutStacked {
		summary += " on narrow pages"
	}

	return ActionSummary{
		Tool:         NameMoveBlock,
		DocumentID:   doc.ID,
		DocumentName: doc.DocumentName,
		Summary:      summary,
	}, nil
}

// Exec applies the move.
func (mb moveBlock) Exec(inp Input) (any, error) {
	var op edit.Operation

	switch mb.Layout {
	case _layoutStacked:
		op = edit.MoveStacked(mb.BlockUID, edit.Position(mb.Position), mb.ReferenceBlockUID)
	default:
		// an omitted layout is the wide one
		op = edit.Move(mb.BlockUID, edit.Position(mb.Position), mb.ReferenceBlockUID)
	}

	if err := inp.ApplyEdit(mb.DocumentID, mb.BranchID, []edit.Operation{op}); err != nil {
		return nil, err
	}

	return blockIDsResult{BlockUIDs: []string{mb.BlockUID}}, nil
}

// nestedWrite is a write to a table row or cell, or a param. These
// change only with the block holding them, so the write replaces that
// block whole.
type nestedWrite struct {
	docTarget

	// doc is the document the write goes to.
	doc *document.Document

	// holder is the block holding uid, as stored.
	holder document.Block

	// holderUID is the uid of holder.
	holderUID string

	// uid is the row, cell or param the write is aimed at.
	uid string

	// content is the markup written at uid.
	content string

	// pos is where content goes against uid.
	pos markup.Position
}

// findNestedWrite returns the write of content at uid when uid names a
// table row or cell, or a param, in doc.
func findNestedWrite(t docTarget, doc *document.Document, uid, content string, pos markup.Position) (nestedWrite, bool) {
	b, ok := doc.Content.FindByUID(uid)
	if !ok {
		return nestedWrite{}, false
	}

	switch b.Type {
	case document.BlockNodeTableRow, document.BlockNodeTableHeader, document.BlockNodeTableCell, document.BlockNodeParamListItem:
	default:
		return nestedWrite{}, false
	}

	holder, found := markup.Readable(doc.Content.Content, uid)
	holderUID, hasUID := holder.UID()

	if !found || !hasUID {
		return nestedWrite{}, false
	}

	return nestedWrite{
		docTarget: t,
		doc:       doc,
		holder:    holder,
		holderUID: holderUID,
		uid:       uid,
		content:   content,
		pos:       pos,
	}, true
}

// summary describes the write with text after building it as exec
// does.
func (nw nestedWrite) summary(inp DescribeInput, tool Name, text string) (ActionSummary, error) {
	if _, _, _, err := nw.rebuildHolder(inp); err != nil {
		return ActionSummary{}, err
	}

	return ActionSummary{
		Tool:         tool,
		DocumentID:   nw.doc.ID,
		DocumentName: nw.doc.DocumentName,
		Summary:      text,
	}, nil
}

// exec replaces the holder with content placed at uid. It returns the
// ids content wrote.
func (nw nestedWrite) exec(inp Input) (blockIDsResult, error) {
	base, rebuilt, written, err := nw.rebuildHolder(inp)
	if err != nil {
		return blockIDsResult{}, err
	}

	if err := inp.CheckDataSources([]document.Block{rebuilt}); err != nil {
		return blockIDsResult{}, err
	}

	if err := inp.ApplyEdit(nw.DocumentID, nw.BranchID, []edit.Operation{edit.Replace(nw.holderUID, rebuilt, base)}); err != nil {
		return blockIDsResult{}, err
	}

	return blockIDsResult{BlockUIDs: written}, nil
}

// rebuildHolder returns the holder as the caller's base holds it, that
// block rebuilt with content placed at uid, and the ids content wrote.
func (nw nestedWrite) rebuildHolder(inp DescribeInput) (document.Block, document.Block, []string, error) {
	base, err := inp.FetchBaseBlock(nw.BranchID, nw.holder)
	if err != nil {
		return document.Block{}, document.Block{}, nil, err
	}

	rebuilt, written, err := markup.Rebuild(base, nw.uid, nw.content, nw.pos)
	if err != nil {
		return document.Block{}, document.Block{}, nil, err
	}

	return base, rebuilt, written, nil
}

// blockIDsResult is what a block insert, replace or move returns.
type blockIDsResult struct {
	// BlockUIDs are the ids of the written blocks, in markup order.
	BlockUIDs []string `json:"block_uids"`
}

// insertAfterPrevious returns first, the operation that writes the first
// block, then the operations that insert each later block after the one
// before it.
func insertAfterPrevious(first edit.Operation, blocks []document.Block) []edit.Operation {
	ops := make([]edit.Operation, 0, len(blocks))
	ops = append(ops, first)

	for i := 1; i < len(blocks); i++ {
		prev, _ := blocks[i-1].UID()
		ops = append(ops, edit.Insert(edit.PositionAfter, prev, blocks[i]))
	}

	return ops
}

// docTarget names the document, and the branch of it, a content tool
// reads or writes. Both are required: the default branch is a branch
// like any other, and its id comes with every document listing.
type docTarget struct {
	// DocumentID names the document.
	DocumentID xid.ID `json:"document_id"`

	// BranchID names the branch.
	BranchID xid.ID `json:"branch_id"`
}

// Validate checks the target names a document and a branch.
func (t docTarget) Validate() error {
	if t.DocumentID.IsNil() {
		return errRequired("document_id")
	}

	if t.BranchID.IsNil() {
		return errRequired("branch_id")
	}

	return nil
}

// position is where a block lands: a side of a reference block, or an
// end of the document.
type position string

// UnmarshalText parses the position, refusing anything outside the
// six values. The schema enum is what the model was shown; the decoder
// is where a value outside it gets reported, named by argument.
func (p *position) UnmarshalText(text []byte) error {
	switch v := position(text); v {
	case _positionBefore, _positionAfter, _positionAbove, _positionBelow, _positionStart, _positionEnd:
		*p = v

		return nil
	default:
		return fmt.Errorf("position must be one of %q, %q, %q, %q, %q or %q, got %q",
			_positionBefore, _positionAfter, _positionAbove, _positionBelow, _positionStart, _positionEnd, text)
	}
}

// relative reports whether the position is taken against a reference
// block rather than an end of the document.
func (p position) relative() bool {
	return p != _positionStart && p != _positionEnd
}

// layout is the grid layout a move changes. The zero value is wide.
type layout string

// UnmarshalText parses the layout, refusing anything but the two
// values.
func (l *layout) UnmarshalText(text []byte) error {
	switch v := layout(text); v {
	case _layoutWide, _layoutStacked:
		*l = v

		return nil
	default:
		return fmt.Errorf("layout must be %q or %q, got %q", _layoutWide, _layoutStacked, text)
	}
}
