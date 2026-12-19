package manager

import (
	"context"
	"log/slog"
	"path"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	"github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

const (
	// _importTimeout bounds creating the pages of an import.
	_importTimeout = 30 * time.Second

	// _storeTimeout bounds storing the files of new documents.
	_storeTimeout = 10 * time.Minute
)

// ImportInput is what an import is made of.
type ImportInput struct {
	// ParentID specifies the page to import under. It is null for the top
	// level.
	ParentID null.Value[xid.ID]

	// Name specifies the name of the page that holds the import. A blank
	// one names it after today's date.
	Name string

	// Upload specifies what the uploaded files hold.
	Upload markdown.Upload
}

// ImportDocuments creates the pages of an upload, stores their files and
// returns what it created. It runs on its own clock, since reading the
// upload may have used up the deadline of ctx.
func (m *Manager) ImportDocuments(ctx context.Context, actor activity.Actor, organizationID string, inp ImportInput) (markdown.Import, error) {
	ctx = context.WithoutCancel(ctx)

	imp, err := m.createImport(ctx, actor, organizationID, inp)
	if err != nil {
		return markdown.Import{}, err
	}

	m.storeFiles(ctx, imp.Files, &imp.Report)

	m.treeCallback(organizationID)

	if len(imp.Tags) > 0 {
		m.tagTreeCallback(organizationID)
	}

	return imp, nil
}

// createImport plans an import and creates its pages.
func (m *Manager) createImport(ctx context.Context, actor activity.Actor, organizationID string, inp ImportInput) (markdown.Import, error) {
	ctx, cancel := context.WithTimeout(ctx, _importTimeout)
	defer cancel()

	slug, err := m.db.FetchOrganizationSlug(ctx, organizationID)
	if err != nil {
		return markdown.Import{}, err
	}

	imp, err := markdown.Plan(inp.Upload.Sources, inp.Upload.Skipped, markdown.Options{
		OrganizationID:   organizationID,
		UserID:           actor.UserID.String,
		ParentID:         inp.ParentID,
		Name:             inp.Name,
		AppURL:           m.opts.AppURL,
		PublicURL:        m.opts.PublicURL,
		OrganizationSlug: slug,
	})
	if err != nil {
		return markdown.Import{}, err
	}

	contents := make([]document.RootBlock, 0, len(imp.Documents))
	for _, doc := range imp.Documents {
		contents = append(contents, doc.Content)
	}

	// nothing checks content core writes itself until an editor loads it,
	// and a tree the schema refuses would not open.
	if err = m.checker.CheckDocuments(ctx, contents); err != nil {
		return markdown.Import{}, err
	}

	if err = m.insertImport(ctx, actor, &imp); err != nil {
		return markdown.Import{}, err
	}

	return imp, nil
}

// insertImport writes the pages of an import with their tags, and puts the
// page that holds them first among its siblings.
func (m *Manager) insertImport(ctx context.Context, actor activity.Actor, imp *markdown.Import) error {
	root := imp.Documents[0]

	tx, err := sqlutil.BeginTx[Tx](ctx, m.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if err = access.AllowsDocumentCreating(ctx, tx, actor.UserID.String, root.OrganizationID, root.ParentID); err != nil {
		return err
	}

	for _, doc := range imp.Documents {
		if err = InsertDocument(ctx, tx, m.searchQueue, actor, doc); err != nil {
			return err
		}
	}

	if err = assignTags(ctx, tx, actor, root.OrganizationID, imp); err != nil {
		return err
	}

	if err = tx.MoveDocumentToTop(ctx, root.ID, root.ParentID, root.OrganizationID); err != nil {
		return err
	}

	return tx.Commit()
}

// assignTags gives the pages of an import the tags they name. A name with
// no tag becomes one when the user may create tags, and is reported as a
// loss otherwise.
func assignTags(ctx context.Context, tx Tx, actor activity.Actor, organizationID string, imp *markdown.Import) error {
	if len(imp.Tags) == 0 {
		return nil
	}

	userID := actor.UserID.String

	creates, err := access.CanManageResource(ctx, tx, userID, organizationID, access.ResourceTags)
	if err != nil {
		return err
	}

	tree, err := tx.FetchTagTree(ctx, organizationID, userID)
	if err != nil {
		return err
	}

	for _, pt := range imp.Tags {
		s, ok := tree.Find(pt.Name)
		if !ok && !creates {
			imp.Report.DropTag(pt.Path)
			continue
		}

		if !ok {
			var t tag.Tag

			t, err = tag.NewTag(tag.CreateInput{TagName: pt.Name, Color: tree.LeastUsedColor()}, organizationID, userID)
			if err != nil {
				return err
			}

			if err = tx.InsertTag(ctx, t); err != nil {
				return err
			}

			s = t.Summary()
			tree = append(tree, s)
		}

		if err = tx.AssignBranchTag(ctx, actor, pt.Document, s.ID); err != nil {
			return err
		}
	}

	return nil
}

// storeFiles stores the files of an import, each row before its object. A
// file that fails is reported as skipped, and its page keeps a broken link
// to it. Its row stays, since the object may exist anyway, and the file
// manager reclaims the two together.
func (m *Manager) storeFiles(ctx context.Context, files []markdown.File, report *markdown.Report) {
	ctx, cancel := context.WithTimeout(ctx, _storeTimeout)
	defer cancel()

	for i, f := range files {
		// once the store time is up, every later call would fail too.
		if err := ctx.Err(); err != nil {
			m.log.Warn(
				"cannot store the remaining imported document files",
				slog.Int("count", len(files)-i),
				slog.String("error", err.Error()),
			)

			for _, rest := range files[i:] {
				report.Skip(rest.Path, markdown.SkipNotStored)
			}

			return
		}

		data, err := f.Bytes()
		if err != nil {
			m.log.Warn(
				"cannot read imported document file",
				slog.String("file_id", f.Row.ID),
				slog.String("error", err.Error()),
			)

			report.Skip(f.Path, markdown.SkipNotStored)

			continue
		}

		if err := m.db.InsertDocumentFile(ctx, f.Row); err != nil {
			logutil.Critical(m.log, err).Error(
				"cannot insert imported document file",
				slog.String("file_id", f.Row.ID),
			)

			report.Skip(f.Path, markdown.SkipNotStored)

			continue
		}

		folder, key := path.Split(f.Row.StorageKey)

		if err := m.storer.Upload(ctx, folder, key, data, f.Row.ContentType); err != nil {
			logutil.Critical(m.log, err).Error(
				"cannot upload imported document file",
				slog.String("file_id", f.Row.ID),
			)

			report.Skip(f.Path, markdown.SkipNotStored)
		}
	}
}

// ContentChecker checks document content against the editor schema.
//
//go:generate ../../../scripts/codegen/mock -t internal ContentChecker content_checker
type ContentChecker interface {
	// CheckDocuments should return an error naming the first document the
	// editor schema refuses.
	CheckDocuments(ctx context.Context, docs []document.RootBlock) error
}
