package document

import (
	"testing"

	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
)

// stubSummaries builds three summaries and returns them with their IDs.
func stubSummaries() (Summaries, []xid.ID) {
	ids := []xid.ID{xid.New(), xid.New(), xid.New()}

	return Summaries{
		{ID: ids[0], DocumentName: "a"},
		{ID: ids[1], DocumentName: "b"},
		{ID: ids[2], DocumentName: "c"},
	}, ids
}

// summaryNames lists the document names of the summaries in order.
func summaryNames(ss []Summary) []string {
	names := make([]string, 0, len(ss))

	for _, s := range ss {
		names = append(names, s.DocumentName)
	}

	return names
}

func Test_Summaries_Swap(t *testing.T) {
	t.Parallel()

	type tcase struct {
		Summaries Summaries
		ID        xid.ID
		SortIndex int
		Result    []string
		Err       error
	}

	cc := map[string]tcase{
		"Moves the summary to the target index": func() tcase {
			ss, ids := stubSummaries()

			return tcase{Summaries: ss, ID: ids[0], SortIndex: 2, Result: []string{"b", "c", "a"}}
		}(),
		"Index above the range fails": func() tcase {
			ss, ids := stubSummaries()

			return tcase{Summaries: ss, ID: ids[0], SortIndex: 3, Err: assert.AnError}
		}(),
		"Index below the range fails": func() tcase {
			ss, ids := stubSummaries()

			return tcase{Summaries: ss, ID: ids[0], SortIndex: -1, Err: assert.AnError}
		}(),
		"Unknown ID fails with not found": func() tcase {
			ss, _ := stubSummaries()

			return tcase{Summaries: ss, ID: xid.New(), Err: errutil.ErrNotFound}
		}(),
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			names := summaryNames(c.Summaries)

			res, err := c.Summaries.Swap(c.ID, c.SortIndex)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, summaryNames(res))

			// the receiver is left untouched.
			assert.Equal(t, names, summaryNames(c.Summaries))
		})
	}
}

func Test_Summaries_SwapShown(t *testing.T) {
	t.Parallel()

	ids := []xid.ID{xid.New(), xid.New(), xid.New(), xid.New()}
	ss := Summaries{
		{ID: ids[0], DocumentName: "a"},
		{ID: ids[1], DocumentName: "hidden"},
		{ID: ids[2], DocumentName: "b"},
		{ID: ids[3], DocumentName: "c"},
	}

	// the caller is shown a, b and c.
	roles := map[xid.ID]access.Role{
		ids[0]: access.RoleEditor,
		ids[2]: access.RoleEditor,
		ids[3]: access.RoleEditor,
	}

	cc := map[string]struct {
		ID        xid.ID
		SortIndex int
		Result    []string
		Err       error
	}{
		"Index above the shown range fails": {
			ID:        ids[3],
			SortIndex: 3,
			Err:       ErrInvalidSortIndex,
		},
		"Index below the shown range fails": {
			ID:        ids[3],
			SortIndex: -1,
			Err:       ErrInvalidSortIndex,
		},
		"Summary moved up among the shown ones": {
			ID:        ids[3],
			SortIndex: 1,
			Result:    []string{"a", "hidden", "c", "b"},
		},
		"Summary moved down among the shown ones": {
			ID:        ids[0],
			SortIndex: 1,
			Result:    []string{"hidden", "b", "a", "c"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			res, err := ss.SwapShown(c.ID, c.SortIndex, roles)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, summaryNames(res))
		})
	}
}

func Test_Summaries_Shown(t *testing.T) {
	t.Parallel()

	root, child, hidden, branchID := xid.New(), xid.New(), xid.New(), xid.New()
	ss := Summaries{
		{
			ID:              root,
			DocumentName:    "Root",
			DefaultBranchID: branchID,
			Icon:            "icon",
			Protected:       true,
			Children: Summaries{
				{ID: child, DocumentName: "Child", DefaultBranchID: branchID},
				{ID: hidden, DocumentName: "Hidden", DefaultBranchID: branchID},
			},
		},
	}

	cc := map[string]struct {
		Roles  map[xid.ID]access.Role
		Result Summaries
	}{
		"Nothing shown": {
			Roles:  map[xid.ID]access.Role{},
			Result: Summaries{},
		},
		"Every shown document with its role": {
			Roles: map[xid.ID]access.Role{
				root:  access.RoleViewer,
				child: access.RoleEditor,
			},
			Result: Summaries{
				{
					ID:              root,
					DocumentName:    "Root",
					DefaultBranchID: branchID,
					Icon:            "icon",
					Protected:       true,
					Role:            access.RoleViewer,
					Children: Summaries{
						{ID: child, DocumentName: "Child", DefaultBranchID: branchID, Role: access.RoleEditor},
					},
				},
			},
		},
		"Hidden parent as a placeholder": {
			Roles: map[xid.ID]access.Role{
				root:  access.RoleHidden,
				child: access.RoleViewer,
			},
			Result: Summaries{
				{
					ID:           root,
					DocumentName: "Root",
					Icon:         "icon",
					Role:         access.RoleHidden,
					Children: Summaries{
						{ID: child, DocumentName: "Child", DefaultBranchID: branchID, Role: access.RoleViewer},
					},
				},
			},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, c.Result, ss.Shown(c.Roles))

			// the receiver is left untouched.
			assert.Len(t, ss[0].Children, 2)
			assert.Empty(t, ss[0].Role)
			assert.Equal(t, "Root", ss[0].DocumentName)
		})
	}
}

func Test_Summaries_Remove(t *testing.T) {
	t.Parallel()

	type tcase struct {
		Summaries Summaries
		ID        xid.ID
		Result    []string
		Err       error
	}

	cc := map[string]tcase{
		"Removes the summary by ID": func() tcase {
			ss, ids := stubSummaries()

			return tcase{Summaries: ss, ID: ids[1], Result: []string{"a", "c"}}
		}(),
		"Unknown ID fails with not found": func() tcase {
			ss, _ := stubSummaries()

			return tcase{Summaries: ss, ID: xid.New(), Err: errutil.ErrNotFound}
		}(),
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			names := summaryNames(c.Summaries)

			res, err := c.Summaries.Remove(c.ID)
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Result, summaryNames(res))

			// the receiver is left untouched.
			assert.Equal(t, names, summaryNames(c.Summaries))
		})
	}
}

func Test_Summaries_Descendants(t *testing.T) {
	t.Parallel()

	type tcase struct {
		Summaries Summaries
		Result    []string
	}

	cc := map[string]tcase{
		"Empty": {Summaries: Summaries{}, Result: []string{}},
		// every summary is followed by its own descendants, so the flat
		// list reads in document order.
		"Nested": func() tcase {
			ss, ids := stubSummaries()
			ss[0].Children = Summaries{{ID: ids[1], DocumentName: "a1", Children: Summaries{
				{ID: ids[2], DocumentName: "a1a"},
			}}}

			return tcase{Summaries: ss, Result: []string{"a", "a1", "a1a", "b", "c"}}
		}(),
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			names := summaryNames(c.Summaries)

			assert.Equal(t, c.Result, summaryNames(c.Summaries.Descendants()))

			// the receiver is left untouched.
			assert.Equal(t, names, summaryNames(c.Summaries))
		})
	}
}
