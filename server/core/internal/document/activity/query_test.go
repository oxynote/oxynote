package activity

import (
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_Sort_Validate(t *testing.T) {
	t.Parallel()

	require.NoError(t, SortNewest.Validate())
	require.NoError(t, SortOldest.Validate())
	testutil.AssertEqualError(t, ErrInvalidSort, Sort("random").Validate())
}

func Test_Sort_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := SortOldest.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "oldest", string(text))
}

func Test_Sort_UnmarshalText(t *testing.T) {
	t.Parallel()

	var s Sort

	require.NoError(t, s.UnmarshalText([]byte(" Oldest ")))
	assert.Equal(t, SortOldest, s)
}

func Test_CommentStatus_Validate(t *testing.T) {
	t.Parallel()

	require.NoError(t, CommentStatusOpen.Validate())
	require.NoError(t, CommentStatusResolved.Validate())
	require.NoError(t, CommentStatusDetached.Validate())
	testutil.AssertEqualError(t, ErrInvalidCommentStatus, CommentStatus("closed").Validate())
}

func Test_CommentStatus_MarshalText(t *testing.T) {
	t.Parallel()

	text, err := CommentStatusOpen.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "open", string(text))
}

func Test_CommentStatus_UnmarshalText(t *testing.T) {
	t.Parallel()

	var cs CommentStatus

	require.NoError(t, cs.UnmarshalText([]byte(" Detached ")))
	assert.Equal(t, CommentStatusDetached, cs)
}

func Test_Cursor_MarshalText(t *testing.T) {
	t.Parallel()

	id := xid.New()

	text, err := Cursor{CreatedAt: time.UnixMicro(1500), ID: id}.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, "1500:"+id.String(), string(text))
}

func Test_Cursor_UnmarshalText(t *testing.T) {
	t.Parallel()

	id := xid.New()

	cc := map[string]struct {
		Text   string
		Result Cursor
		Err    error
	}{
		"No separator": {
			Text: id.String(),
			Err:  _errInvalidCursor,
		},
		"Invalid time": {
			Text: "now:" + id.String(),
			Err:  _errInvalidCursor,
		},
		"Invalid ID": {
			Text: "1500:entry",
			Err:  _errInvalidCursor,
		},
		"Successful unmarshal": {
			Text:   "1500:" + id.String(),
			Result: Cursor{CreatedAt: time.UnixMicro(1500).UTC(), ID: id},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			var res Cursor

			err := res.UnmarshalText([]byte(c.Text))
			testutil.AssertEqualError(t, c.Err, err)
			assert.Equal(t, c.Result, res)
		})
	}
}

func Test_Query_Validate(t *testing.T) {
	cc := map[string]struct {
		Query Query
		Err   error
	}{
		"Unknown category": {
			Query: Query{Categories: []Category{CategoryComment, "edit"}},
			Err:   ErrInvalidCategory,
		},
		"Unknown actor kind": {
			Query: Query{ActorKinds: []document.ActorKind{document.ActorKindUser, "robot"}},
			Err:   document.ErrInvalidActorKind,
		},
		"Unknown comment status": {
			Query: Query{CommentStatuses: []CommentStatus{CommentStatusOpen, "closed"}},
			Err:   ErrInvalidCommentStatus,
		},
		"Unknown sort": {
			Query: Query{Sort: "random"},
			Err:   ErrInvalidSort,
		},
		"Limit above the max": {
			Query: Query{Limit: _maxLimit + 1},
			Err:   ErrInvalidLimit,
		},
		"Empty query": {},
		"Known values and the max limit": {
			Query: Query{
				Categories:      []Category{CategoryComment, CategoryReview},
				ActorKinds:      []document.ActorKind{document.ActorKindMCP},
				CommentStatuses: []CommentStatus{CommentStatusOpen, CommentStatusDetached},
				Sort:            SortOldest,
				Limit:           _maxLimit,
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			testutil.AssertEqualError(t, c.Err, c.Query.Validate())
		})
	}
}

func Test_Query_PageSize(t *testing.T) {
	cc := map[string]struct {
		Query  Query
		Result uint64
	}{
		"No limit":            {Result: _defaultLimit},
		"Limit inside a page": {Query: Query{Limit: 10}, Result: 10},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, c.Query.PageSize())
		})
	}
}

func Test_Page_Refs(t *testing.T) {
	t.Parallel()

	page := Page{Entries: []Entry{
		{
			Branch: null.ValueFrom(BranchRef{ID: xid.New()}),
			Data:   &DocumentMoved{Parent: null.ValueFrom(DocumentRef{ID: xid.New()})},
		},
		{Data: &NoData{}},
	}}

	refs := page.Refs()
	require.Len(t, refs.Branches, 1)
	require.Len(t, refs.Documents, 1)

	// the refs are the ones in the page, so setting a name sets it there.
	refs.Branches[0].Name = "main"
	refs.Documents[0].V.Name = "Parent"

	assert.Equal(t, "main", page.Entries[0].Branch.V.Name)
	assert.Equal(t, "Parent", page.Entries[0].Data.(*DocumentMoved).Parent.V.Name)
}

func Test_Page_CommentRefs(t *testing.T) {
	t.Parallel()

	thread, change, replied, detached := &Thread{}, &CommentChange{}, &CommentReplied{}, &CommentDetached{}
	page := Page{Entries: []Entry{{Data: thread}, {Data: &NoData{}}, {Data: change}, {Data: replied}, {Data: detached}}}

	refs := page.CommentRefs()
	require.Len(t, refs, 4)
	assert.Same(t, &thread.Comment, refs[0])
	assert.Same(t, &change.Comment, refs[1])
	assert.Same(t, &replied.Comment, refs[2])
	assert.Same(t, &detached.Comment, refs[3])
}

func Test_Page_SetComments(t *testing.T) {
	t.Parallel()

	c := comment.Comment{
		ID:     xid.New(),
		UserID: null.StringFrom("user1"),
		Anchor: null.ValueFrom(comment.Anchor{Text: "quote"}),
	}
	gone := xid.New()

	page := Page{Entries: []Entry{
		{Data: &Thread{Comment: CommentRef{ID: c.ID}}},
		{Data: &CommentChange{Comment: CommentRef{ID: c.ID}}},
		{Data: &Thread{Comment: CommentRef{ID: gone}}},
	}}
	page.SetComments(map[xid.ID]comment.Comment{c.ID: c})

	ref := CommentRef{ID: c.ID, AuthorID: c.UserID, Anchor: c.Anchor}
	assert.Equal(t, &Thread{Comment: ref, Thread: &c}, page.Entries[0].Data)
	assert.Equal(t, &CommentChange{Comment: ref}, page.Entries[1].Data)
	assert.Equal(t, &Thread{Comment: CommentRef{ID: gone}}, page.Entries[2].Data)
}
