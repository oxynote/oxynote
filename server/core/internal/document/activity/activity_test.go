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
