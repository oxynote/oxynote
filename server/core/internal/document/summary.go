package document

import (
	"net/http"
	"slices"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/pkg/errutil"
	"github.com/oxynote/oxynote/server/core/pkg/sliceutil"
	"github.com/rs/xid"
)

// ErrInvalidSortIndex is returned when a sort index is outside the list
// of siblings.
var ErrInvalidSortIndex = errutil.New(http.StatusBadRequest, "document_summary.invalid_sort_index", "sort index is out of range")

// Summaries is a collection of Summary objects.
type Summaries []Summary

// Swap returns a copy of the Summaries slice with the summary moved to the
// given sort index. The receiver is left untouched.
func (ss Summaries) Swap(id xid.ID, sortIndex int) (Summaries, error) {
	if sortIndex < 0 || sortIndex >= len(ss) {
		return nil, ErrInvalidSortIndex
	}

	index := slices.IndexFunc(ss, func(d Summary) bool {
		return d.ID == id
	})
	if index == -1 {
		return nil, errutil.ErrNotFound
	}

	nss := slices.Clone(ss)
	sliceutil.Move(nss, index, sortIndex)

	return nss, nil
}

// SwapShown is Swap with the sort index counted among the summaries in
// roles, the ones the caller is shown. The other summaries keep their
// place.
func (ss Summaries) SwapShown(id xid.ID, sortIndex int, roles map[xid.ID]access.Role) (Summaries, error) {
	shown := ss.Shown(roles)
	if sortIndex < 0 || sortIndex >= len(shown) {
		return nil, ErrInvalidSortIndex
	}

	// the summary takes the place of the shown one it lands on, so it
	// ends up beside the same shown neighbours in the full list.
	index := slices.IndexFunc(ss, func(s Summary) bool {
		return s.ID == shown[sortIndex].ID
	})

	return ss.Swap(id, index)
}

// Shown returns a copy of the tree holding only the summaries in roles,
// each with its role. A hidden one is a placeholder that keeps only its
// id, so the summaries below it still have a place.
func (ss Summaries) Shown(roles map[xid.ID]access.Role) Summaries {
	res := make(Summaries, 0, len(ss))

	for _, s := range ss {
		role, ok := roles[s.ID]
		if !ok {
			continue
		}

		s.Role = role

		if s.Children != nil {
			s.Children = s.Children.Shown(roles)
		}

		if role == access.RoleHidden {
			s.DocumentName = ""
			s.DefaultBranchID = xid.ID{}
			s.Icon = ""
			s.Protected = false
		}

		res = append(res, s)
	}

	return res
}

// Remove returns a copy of the Summaries slice without the summary carrying
// the given id. The receiver is left untouched.
func (ss Summaries) Remove(id xid.ID) (Summaries, error) {
	index := slices.IndexFunc(ss, func(d Summary) bool {
		return d.ID == id
	})
	if index == -1 {
		return nil, errutil.ErrNotFound
	}

	return slices.Delete(slices.Clone(ss), index, index+1), nil
}

// Descendants returns every summary in the tree, depth-first, in
// document order: each summary is followed by its own descendants. The
// receiver is left untouched.
func (ss Summaries) Descendants() []Summary {
	out := make([]Summary, 0, len(ss))

	for _, s := range ss {
		out = append(out, s)
		out = append(out, s.Children.Descendants()...)
	}

	return out
}

// Summary represents summary of the document.
type Summary struct {
	// ID is the unique identifier for the document.
	ID xid.ID `json:"id" db:"id"`

	// DocumentName is the name of the document.
	DocumentName string `json:"documentName" db:"document_name"`

	// DefaultBranchID is the identifier of the document's default branch,
	// the one a reader lands on without naming a branch.
	DefaultBranchID xid.ID `json:"defaultBranchId" db:"default_branch_id"`

	// Icon is the icon associated with the document.
	Icon string `json:"icon" db:"icon"`

	// Protected indicates whether the document is protected.
	Protected bool `json:"protected" db:"protected"`

	// Role specifies the caller's role on the document. A hidden
	// document is listed only as an unnamed placeholder above ones they
	// can view.
	Role access.Role `json:"role,omitempty" db:"-"`

	// Children are the child elements of this document.
	Children Summaries `json:"children,omitempty" db:"children"`
}

// SwapInput is the input tree for swapping documents.
type SwapInput struct {
	// ID is the identifier of the document to swap.
	ID xid.ID `json:"id"`

	// ParentID is the identifier of the expected parent document.
	ParentID null.Value[xid.ID] `json:"parentId"`

	// SortIndex is the index used to sort documents within the parent.
	SortIndex int `json:"sortIndex"`
}
