package document

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/guregu/null/v5"
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	"github.com/oxynote/oxynote/server/core/internal/document/activity"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/logutil"
	"github.com/oxynote/oxynote/server/core/pkg/sqlutil"
	"github.com/rs/xid"
)

// _maxImportBytes is the most bytes an import request holds, the same as
// the front door allows.
const _maxImportBytes = 30 << 20

// ImportDocuments creates pages from an uploaded zip archive or from
// Markdown files with their images. Each file part's file name is its
// path inside the import.
func (h *Handler) ImportDocuments(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	req, err := readImport(w, r)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	slug, err := h.db.FetchOrganizationSlug(r.Context(), session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	plan, err := markdown.Plan(req.sources, req.skipped, markdown.Options{
		OrganizationID:   session.ActiveOrganizationID,
		UserID:           session.UserID,
		ParentID:         req.parentID,
		Name:             req.name,
		AppURL:           h.appURL,
		PublicURL:        h.publicURL,
		OrganizationSlug: slug,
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
	if err := h.checker.CheckDocuments(r.Context(), contents); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	if err := h.insertImportTx(r.Context(), plan.Documents, session); err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	h.storeImportFiles(r.Context(), plan.Files, &plan.Report)

	if h.tree.changeCallback != nil {
		h.tree.changeCallback(session.ActiveOrganizationID, req.parentID)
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
	)
}

// insertImportTx writes the pages of an import in one transaction, each
// as a create writes it, and puts the first one first among its siblings.
func (h *Handler) insertImportTx(ctx context.Context, docs []documentCore.Document, session auth.Session) error {
	tx, err := sqlutil.BeginTx[Tx](ctx, h.db)
	if err != nil {
		return err
	}

	defer tx.Rollback() //nolint:errcheck // error provides no meaningful info

	if docs[0].ParentID.Valid {
		if err = tx.CheckDocumentExists(ctx, docs[0].ParentID.V, session.ActiveOrganizationID); err != nil {
			return err
		}
	}

	for _, doc := range docs {
		entry := activity.NewDocumentCreated(activity.UserActor(session.UserID), doc)

		if err = h.insertDocumentRows(ctx, tx, doc, entry, null.Value[xid.ID]{}, nil, session); err != nil {
			return err
		}
	}

	if err = moveDocumentToTop(ctx, tx, docs[0], session.ActiveOrganizationID); err != nil {
		return err
	}

	return tx.Commit()
}

// storeImportFiles stores the files the imported pages refer to, each
// row before its object, after the pages are committed. A file that fails
// is reported as skipped, and its page keeps a broken link to it.
func (h *Handler) storeImportFiles(ctx context.Context, files []markdown.File, report *markdown.Report) {
	for _, f := range files {
		if err := h.db.InsertDocumentFile(ctx, f.File); err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot insert imported document file",
				slog.String("file_id", f.File.ID),
			)

			report.Skip(f.Path, markdown.SkipNotStored)

			continue
		}

		folder, key := path.Split(f.File.StorageKey)

		if err := h.storer.Upload(ctx, folder, key, f.Data, f.File.ContentType); err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot upload imported document file",
				slog.String("file_id", f.File.ID),
			)

			if derr := h.db.DeleteDocumentFile(ctx, f.File.ID); derr != nil {
				h.log.Error(
					"cannot delete imported document file row",
					slog.String("file_id", f.File.ID),
					slog.String("error", derr.Error()),
				)
			}

			report.Skip(f.Path, markdown.SkipNotStored)
		}
	}
}

// importRequest is what an import request asks for.
type importRequest struct {
	// parentID is the page to import under, null for the top level.
	parentID null.Value[xid.ID]

	// name is the uploaded zip's name without its extension, or empty.
	name string

	// sources are the files the import takes.
	sources []markdown.Source

	// skipped are the files the import leaves out.
	skipped []markdown.Skipped
}

// readImport reads an import request. One file named *.zip is an archive,
// and any other files are the import itself.
func readImport(w http.ResponseWriter, r *http.Request) (importRequest, error) {
	var req importRequest

	r.Body = http.MaxBytesReader(w, r.Body, _maxImportBytes)

	reader, err := r.MultipartReader()
	if err != nil {
		return importRequest{}, httpserver.ErrInvalidForm
	}

	var files []markdown.Source

	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}

		if partErr != nil {
			return importRequest{}, readError(partErr)
		}

		data, readErr := io.ReadAll(part)
		if readErr != nil {
			return importRequest{}, readError(readErr)
		}

		switch part.FormName() {
		case "parentId":
			id, idErr := xid.FromString(string(data))
			if idErr != nil {
				return importRequest{}, httpserver.ErrInvalidForm
			}

			req.parentID = null.ValueFrom(id)
		case "file":
			files = append(files, markdown.Source{Path: partPath(part.Header.Get("Content-Disposition")), Data: data})
		}
	}

	if len(files) == 1 && strings.EqualFold(path.Ext(files[0].Path), ".zip") {
		req.name = strings.TrimSuffix(path.Base(files[0].Path), path.Ext(files[0].Path))
		req.sources, req.skipped, err = markdown.ReadZip(files[0].Data)

		return req, err
	}

	req.sources, req.skipped, err = markdown.ReadFiles(files)

	return req, err
}

// partPath returns the file name a multipart part was sent with, path
// and all. mime/multipart keeps only its last segment.
func partPath(disposition string) string {
	_, params, err := mime.ParseMediaType(disposition)
	if err != nil {
		return ""
	}

	return params["filename"]
}

// readError maps an error from reading an import request to the one its
// caller answers with: an import past _maxImportBytes is too large, and
// any other failure is a malformed form.
func readError(err error) error {
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		return markdown.ErrTooLarge
	}

	return httpserver.ErrInvalidForm
}

// ContentChecker checks document content against the editor schema.
//
//go:generate ../../../../scripts/codegen/mock -t internal ContentChecker content_checker
type ContentChecker interface {
	// CheckDocuments should return an error naming the first document the
	// editor schema refuses.
	CheckDocuments(ctx context.Context, docs []documentCore.RootBlock) error
}
