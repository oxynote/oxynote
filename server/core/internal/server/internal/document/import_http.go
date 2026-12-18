package document

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"time"

	"github.com/guregu/null/v5"
	"github.com/oxynote/oxynote/server/core/internal/access"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/tag"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

const (
	// _uploadTimeout bounds the reading of an import upload, and then the
	// storing of its files. The server stops reading any request after a
	// minute, but a large upload on a slow link takes longer.
	_uploadTimeout = 10 * time.Minute

	// _importTimeout bounds the work between reading the upload and
	// storing its files.
	_importTimeout = 30 * time.Second
)

// ImportDocuments creates pages from an uploaded zip archive or from
// Markdown files with their images. Each file part's file name is its
// path inside the import.
func (h *Handler) ImportDocuments(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	if err := http.NewResponseController(w).SetReadDeadline(timeutil.Now().Add(_uploadTimeout)); err != nil {
		// the upload keeps the server's own deadline.
		h.log.Warn(
			"cannot extend import upload deadline",
			slog.String("error", err.Error()),
		)
	}

	spool, err := os.CreateTemp("", "oxynote-import-*")
	if err != nil {
		httpserver.RespondError(h.log, w, fmt.Errorf("creating import spool: %w", err))
		return
	}

	defer func() {
		if cerr := errors.Join(spool.Close(), os.Remove(spool.Name())); cerr != nil {
			h.log.Error(
				"cannot remove import spool",
				slog.String("error", cerr.Error()),
			)
		}
	}()

	req, err := readImport(w, r, spool)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	// the request's own deadline started before the upload was read.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), _importTimeout)
	defer cancel()

	slug, err := h.db.FetchOrganizationSlug(ctx, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	keepTag, err := h.fetchKeepTag(ctx, session)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	plan, err := markdown.Plan(req.upload.Sources, req.upload.Skipped, markdown.Options{
		OrganizationID:   session.ActiveOrganizationID,
		UserID:           session.UserID,
		ParentID:         req.parentID,
		Name:             req.name,
		AppURL:           h.appURL,
		PublicURL:        h.publicURL,
		OrganizationSlug: slug,
		KeepTag:          keepTag,
	})
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	contents := make([]documentCore.RootBlock, 0, len(plan.Documents))
	for _, doc := range plan.Documents {
		contents = append(contents, doc.Content)
	}

	// nothing checks content core writes itself until an editor loads it,
	// and a tree the schema refuses would not open.
	if err := h.checker.CheckDocuments(ctx, contents); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err := h.insertDocumentsTx(ctx, plan.Documents, plan.Tags, session); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	storeCtx, storeCancel := context.WithTimeout(context.WithoutCancel(r.Context()), _uploadTimeout)
	defer storeCancel()

	h.storeImportFiles(storeCtx, plan.Files, &plan.Report)

	h.NotifyTreeChange(session.ActiveOrganizationID)

	if len(plan.Tags) > 0 {
		h.tags.NotifyTreeChange(session.ActiveOrganizationID)
	}

	httpserver.Respond(
		h.log,
		w,
		struct {
			DocumentID xid.ID               `json:"documentId"`
			Pages      int                  `json:"pages"`
			Losses     []markdown.LossGroup `json:"losses"`
			Skipped    []markdown.Skipped   `json:"skipped"`
		}{
			DocumentID: plan.Documents[0].ID,
			Pages:      len(plan.Documents),
			Losses:     plan.Report.Losses,
			Skipped:    plan.Report.Skipped,
		},
		http.StatusCreated,
		httpserver.LocationHeader(path.Join(path.Dir(r.URL.Path), plan.Documents[0].ID.String())),
	)
}

// fetchKeepTag returns which tag names an import by the session's user
// keeps. Only owners and tag managers create tags, so anyone else keeps
// the names of tags that exist.
func (h *Handler) fetchKeepTag(ctx context.Context, session auth.Session) (func(string) bool, error) {
	manager, err := h.access.CanManageResource(ctx, session.UserID, session.ActiveOrganizationID, access.ResourceTags)
	if err != nil {
		return nil, err
	}

	if manager {
		return func(string) bool { return true }, nil
	}

	tree, err := h.db.FetchTagTree(ctx, session.ActiveOrganizationID, session.UserID)
	if err != nil {
		return nil, err
	}

	return func(name string) bool {
		_, ok := tree.Find(name)
		return ok
	}, nil
}

// insertDocumentsTx writes new documents in one transaction, each as a
// create writes it with the tags it is given, and puts the first one first
// among its siblings. Its parent comes first, and every other parent before
// its children.
func (h *Handler) insertDocumentsTx(
	ctx context.Context,
	docs []documentCore.Document,
	tags map[xid.ID][]string,
	session auth.Session,
) error {
	if docs[0].ParentID.Valid {
		err := h.access.AllowsDocumentRole(
			ctx,
			session.UserID,
			session.ActiveOrganizationID,
			docs[0].ParentID.V,
			access.RoleEditor,
		)
		if err != nil {
			return err
		}
	}

	tx, err := sqlutil.BeginTx[Tx](ctx, h.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	for _, doc := range docs {
		entry := activity.NewDocumentCreated(activity.UserActor(session.UserID), doc)

		if err = h.insertDocument(ctx, tx, doc, entry, null.Value[xid.ID]{}, nil, session); err != nil {
			return err
		}
	}

	// the other documents sit below the first, so they inherit its rules.
	if !docs[0].ParentID.Valid {
		if err = tx.ReplaceDocumentRules(ctx, activity.UserActor(session.UserID), access.CreatorRules(docs[0].ID, session.UserID), session.ActiveOrganizationID); err != nil {
			return err
		}
	}

	if err = assignImportedTags(ctx, tx, docs, tags, session); err != nil {
		return err
	}

	if err = moveDocumentToTop(ctx, tx, docs[0], session.ActiveOrganizationID); err != nil {
		return err
	}

	return tx.Commit()
}

// assignImportedTags makes each document's branch carry the tags named in
// tags under the document's id. A name matches a tag as tag.Summaries.Find
// does, and a name with no tag becomes one.
func assignImportedTags(
	ctx context.Context,
	tx Tx,
	docs []documentCore.Document,
	tags map[xid.ID][]string,
	session auth.Session,
) error {
	if len(tags) == 0 {
		return nil
	}

	tree, err := tx.FetchTagTree(ctx, session.ActiveOrganizationID, session.UserID)
	if err != nil {
		return err
	}

	for _, doc := range docs {
		for _, name := range tags[doc.ID] {
			s, ok := tree.Find(name)
			if !ok {
				t, err := tag.NewTag(
					tag.CreateInput{TagName: name, Color: tree.LeastUsedColor()},
					session.ActiveOrganizationID,
					session.UserID,
				)
				if err != nil {
					return err
				}

				if err = tx.InsertTag(ctx, t); err != nil {
					return err
				}

				s = t.Summary()
				tree = append(tree, s)
			}

			changed, err := tx.AssignBranchTag(ctx, session.ActiveOrganizationID, doc.ID, doc.BranchID, s.ID)
			if err != nil {
				return err
			}

			if !changed {
				continue
			}

			err = tx.RecordDocumentTagChange(
				ctx,
				activity.UserActor(session.UserID),
				activity.TypeTagAssigned,
				doc,
				s.ID,
			)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// storeImportFiles stores the files the imported pages refer to, each
// row before its object, after the pages are committed. A file that fails
// is reported as skipped, and its page keeps a broken link to it. A row
// whose upload failed stays, since the object may exist anyway, and the
// file manager reclaims the two together.
func (h *Handler) storeImportFiles(ctx context.Context, files []markdown.File, report *markdown.Report) {
	for i, f := range files {
		// once the store time is up, every later call would fail too.
		if err := ctx.Err(); err != nil {
			h.log.Warn(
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
			h.log.Warn(
				"cannot read imported document file",
				slog.String("file_id", f.Row.ID),
				slog.String("error", err.Error()),
			)

			report.Skip(f.Path, markdown.SkipNotStored)

			continue
		}

		if err := h.db.InsertDocumentFile(ctx, f.Row); err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot insert imported document file",
				slog.String("file_id", f.Row.ID),
			)

			report.Skip(f.Path, markdown.SkipNotStored)

			continue
		}

		folder, key := path.Split(f.Row.StorageKey)

		if err := h.storer.Upload(ctx, folder, key, data, f.Row.ContentType); err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot upload imported document file",
				slog.String("file_id", f.Row.ID),
			)

			report.Skip(f.Path, markdown.SkipNotStored)
		}
	}
}

// importRequest is what an import request asks for.
type importRequest struct {
	// parentID is the page to import under, null for the top level.
	parentID null.Value[xid.ID]

	// name is the name of the page that holds the import, or empty.
	name string

	// upload is what the uploaded files hold.
	upload markdown.Upload
}

// readImport reads an import request: optional parentId and name fields,
// and one or more file parts, each named by its path inside the import. The files
// are written to spool, one after another.
func readImport(w http.ResponseWriter, r *http.Request, spool *os.File) (importRequest, error) {
	var (
		req    importRequest
		parts  []markdown.Part
		offset int64
	)

	r.Body = http.MaxBytesReader(w, r.Body, markdown.MaxUploadBytes)

	reader, err := r.MultipartReader()
	if err != nil {
		return importRequest{}, httpserver.ErrInvalidForm
	}

	for {
		part, partErr := reader.NextPart()
		if partErr != nil {
			if errors.Is(partErr, io.EOF) {
				break
			}

			return importRequest{}, uploadError(partErr)
		}

		// mime/multipart keeps only the last segment of a file name, so
		// the header is read here to keep its path.
		_, params, headerErr := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if headerErr != nil {
			return importRequest{}, httpserver.ErrInvalidForm
		}

		switch params["name"] {
		case "parentId":
			value, readErr := io.ReadAll(part)
			if readErr != nil {
				return importRequest{}, uploadError(readErr)
			}

			id, idErr := xid.FromString(string(value))
			if idErr != nil {
				return importRequest{}, httpserver.ErrInvalidForm
			}

			req.parentID = null.ValueFrom(id)
		case "name":
			value, readErr := io.ReadAll(part)
			if readErr != nil {
				return importRequest{}, uploadError(readErr)
			}

			req.name = string(value)
		case "file":
			size, copyErr := io.Copy(spool, part)
			if copyErr != nil {
				return importRequest{}, uploadError(copyErr)
			}

			parts = append(parts, markdown.Part{Path: params["filename"], Offset: offset, Size: size})
			offset += size
		}
	}

	req.upload, err = markdown.ReadUpload(spool, parts)

	return req, err
}

// uploadError returns the error a failed read of an import upload answers
// with: the upload is too large, its form cannot be read, or the spool
// file cannot be written.
func uploadError(err error) error {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return markdown.ErrTooLarge
	}

	if _, ok := errors.AsType[*fs.PathError](err); ok {
		return fmt.Errorf("writing import spool: %w", err)
	}

	return httpserver.ErrInvalidForm
}

// TagNotifier tells connected clients that the tag tree changed.
//
//go:generate ../../../../scripts/codegen/mock -t internal TagNotifier tag_notifier
type TagNotifier interface {
	// NotifyTreeChange should tell subscribers that the tag tree of
	// organizationID changed.
	NotifyTreeChange(organizationID string)
}

// ContentChecker checks document content against the editor schema.
//
//go:generate ../../../../scripts/codegen/mock -t internal ContentChecker content_checker
type ContentChecker interface {
	// CheckDocuments should return an error naming the first document the
	// editor schema refuses.
	CheckDocuments(ctx context.Context, docs []documentCore.RootBlock) error
}
