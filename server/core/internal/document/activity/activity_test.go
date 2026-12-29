package activity

import (
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
)

func Test_newEntry(t *testing.T) {
	t.Parallel()

	docID, branchID := xid.New(), xid.New()
	at := timeutil.Now().Add(-time.Hour)

	e := newEntry(document.UserActor("user1"), "org1", docID, null.ValueFrom(branchID), TypeReviewApproved, &NoData{}, at)

	assert.True(t, at.Truncate(time.Second).Equal(e.ID.Time()))
	assert.Equal(t, Entry{
		ID:             e.ID,
		OrganizationID: "org1",
		DocumentID:     docID,
		Branch:         null.ValueFrom(BranchRef{ID: branchID}),
		Actor:          document.UserActor("user1"),
		Type:           TypeReviewApproved,
		Data:           &NoData{},
		CreatedAt:      at,
		UpdatedAt:      at,
	}, e)
}

func Test_Entry_Decode(t *testing.T) {
	cc := map[string]struct {
		Type   Type
		Data   string
		Result any
		Err    error
	}{
		"Malformed data": {
			Type: TypeBranchRenamed,
			Data: `[]`,
			Err:  assert.AnError,
		},
		"Type with no data": {
			Type:   TypeDocumentCreated,
			Data:   `{}`,
			Result: &NoData{},
		},
		"Type with data": {
			Type:   TypeBranchRenamed,
			Data:   `{"from":"a","to":"b"}`,
			Result: &ValueChange{From: "a", To: "b"},
		},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			e := Entry{Type: c.Type}

			err := e.Decode([]byte(c.Data))
			testutil.AssertEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, Entry{Type: c.Type, Data: c.Result}, e)
		})
	}
}

func Test_Entry_Takes(t *testing.T) {
	now := timeutil.Now()
	user := document.UserActor("user1")

	cc := map[string]struct {
		Data      any
		Later     Entry
		LastMerge time.Time
		Result    bool
	}{
		"Value that starts where the entry ends": {
			Data:   &ValueChange{From: "a", To: "b"},
			Later:  Entry{Actor: user, CreatedAt: now, Data: &ValueChange{From: "b", To: "c"}},
			Result: true,
		},
		"Value that starts elsewhere": {
			Data:  &ValueChange{From: "a", To: "b"},
			Later: Entry{Actor: user, CreatedAt: now, Data: &ValueChange{From: "c", To: "d"}},
		},
		"Same actor inside the window":   {Later: Entry{Actor: user, CreatedAt: now.Add(29 * time.Minute)}, Result: true},
		"Same actor past the window":     {Later: Entry{Actor: user, CreatedAt: now.Add(30 * time.Minute)}},
		"Another actor":                  {Later: Entry{Actor: document.MCPActor("user1", "c1"), CreatedAt: now}},
		"Merge before the entry changed": {Later: Entry{Actor: user, CreatedAt: now}, LastMerge: now, Result: true},
		"Merge since the entry changed":  {Later: Entry{Actor: user, CreatedAt: now}, LastMerge: now.Add(time.Second)},
	}

	for cn, c := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			e := Entry{Actor: user, Data: c.Data, CreatedAt: now, UpdatedAt: now}
			assert.Equal(t, c.Result, e.Takes(c.Later, c.LastMerge))
		})
	}
}

func Test_Entry_Extend(t *testing.T) {
	t.Parallel()

	first, last, at := xid.New(), xid.New(), timeutil.Now()

	edit := Entry{Data: &ContentEdited{FirstVersionID: first, LastVersionID: first}}
	edit.Extend(Entry{Data: &ContentEdited{FirstVersionID: last, LastVersionID: last}, CreatedAt: at})
	assert.Equal(t, Entry{Data: &ContentEdited{FirstVersionID: first, LastVersionID: last}, UpdatedAt: at}, edit)

	rename := Entry{Data: &ValueChange{From: "a", To: "b"}}
	rename.Extend(Entry{Data: &ValueChange{From: "b", To: "c"}, CreatedAt: at})
	assert.Equal(t, Entry{Data: &ValueChange{From: "a", To: "c"}, UpdatedAt: at}, rename)
}

func Test_Entry_Undone(t *testing.T) {
	t.Parallel()

	assert.True(t, (&Entry{Data: &ValueChange{From: "a", To: "a"}}).Undone())
	assert.False(t, (&Entry{Data: &ValueChange{From: "a", To: "b"}}).Undone())
	assert.False(t, (&Entry{Data: &NoData{}}).Undone())
}
