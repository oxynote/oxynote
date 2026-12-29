package db

import (
	"testing"
	"time"

	"github.com/guregu/null/v5"
	"github.com/jmoiron/sqlx"
	"github.com/oxynote/oxynote/server/core/internal/document/comment"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/testutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fetchDocumentCommentRevisionTexts reads the texts of the comment's revisions,
// oldest first.
func fetchDocumentCommentRevisionTexts(t *testing.T, db *DB, id xid.ID) []comment.Content {
	t.Helper()

	var texts []comment.Content

	require.NoError(t, sqlx.SelectContext(
		t.Context(),
		db.sql,
		&texts,
		`SELECT content FROM document_comment_revisions
		WHERE fk_document_comment_id = $1
		ORDER BY created_at, id`,
		id,
	))

	return texts
}

func Test_agent_recordDocumentCommentRevision(t *testing.T) {
	type tcase struct {
		Comment comment.Comment
		// Texts lists the comment's revisions afterwards, oldest first.
		Texts []comment.Content
		Err   error
	}

	cc := map[string]func(*testing.T, *DB) tcase{
		"Non-existent comment": func(_ *testing.T, _ *DB) tcase {
			return tcase{
				Comment: comment.Comment{
					ID:             xid.New(),
					OrganizationID: "non-existent-org-id",
					Content:        comment.Content{"text": "hello"},
					CreatedAt:      timeutil.Now().Truncate(time.Microsecond),
				},
				Err: assert.AnError,
			}
		},
		"Successful insert": func(t *testing.T, db *DB) tcase {
			c := prepDocumentComments(t, db, 1, nil)[0]
			first := c.Content

			c.Content = comment.Content{"text": "edited"}
			c.UpdatedAt = null.TimeFrom(c.CreatedAt.Add(time.Minute))

			return tcase{
				Comment: c,
				Texts:   []comment.Content{first, c.Content},
			}
		},
	}

	for cn, cfn := range cc {
		t.Run(cn, func(t *testing.T) {
			t.Parallel()

			db := prepTempDB(t)
			c := cfn(t, db)

			err := sqlutil.WrapTx(t.Context(), db.sql, func(tx *sqlx.Tx) error {
				return db.recordDocumentCommentRevision(t.Context(), tx, comment.NewRevision(c.Comment))
			})
			testutil.RequireEqualError(t, c.Err, err)

			if err != nil {
				return
			}

			assert.Equal(t, c.Texts, fetchDocumentCommentRevisionTexts(t, db, c.Comment.ID))
		})
	}
}
