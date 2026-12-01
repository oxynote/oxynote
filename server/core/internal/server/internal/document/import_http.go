package document

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"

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

	plan, err := markdown.Plan(req.upload.Sources, req.upload.Skipped, markdown.Options{
		OrganizationID:   session.ActiveOrganizationID,
		UserID:           session.UserID,
		ParentID:         req.parentID,
		Name:             req.upload.Name,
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

	if err := h.insertDocumentsTx(r.Context(), plan.Documents, session); err != nil {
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

// insertDocumentsTx writes new documents in one transaction, each as a
// create writes it, and puts the first one first among its siblings. Its
// parent comes first, and every other parent before its children.
func (h *Handler) insertDocumentsTx(ctx context.Context, docs []documentCore.Document, session auth.Session) error {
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

		if err = h.insertDocument(ctx, tx, doc, entry, null.Value[xid.ID]{}, nil, session); err != nil {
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
		if err := h.db.InsertDocumentFile(ctx, f.Row); err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot insert imported document file",
				slog.String("file_id", f.Row.ID),
			)

			report.Skip(f.Path, markdown.SkipNotStored)

			continue
		}

		folder, key := path.Split(f.Row.StorageKey)

		if err := h.storer.Upload(ctx, folder, key, f.Data, f.Row.ContentType); err != nil {
			logutil.Critical(h.log, err).Error(
				"cannot upload imported document file",
				slog.String("file_id", f.Row.ID),
			)

			if derr := h.db.DeleteDocumentFile(ctx, f.Row.ID); derr != nil {
				h.log.Error(
					"cannot delete imported document file row",
					slog.String("file_id", f.Row.ID),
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

	// upload is what the uploaded files hold.
	upload markdown.Upload
}

// readImport reads an import request: an optional parentId field and one
// or more file parts, each named by its path inside the import.
func readImport(w http.ResponseWriter, r *http.Request) (importRequest, error) {
	var (
		req   importRequest
		files []markdown.Source
	)

	r.Body = http.MaxBytesReader(w, r.Body, markdown.MaxUploadBytes)

	reader, err := r.MultipartReader()
	if err != nil {
		return importRequest{}, httpserver.ErrInvalidForm
	}

	for {
		part, partErr := reader.NextPart()
		if errors.Is(partErr, io.EOF) {
			break
		}

		var data []byte
		if partErr == nil {
			data, partErr = io.ReadAll(part)
		}

		if partErr != nil {
			if _, ok := errors.AsType[*http.MaxBytesError](partErr); ok {
				return importRequest{}, markdown.ErrTooLarge
			}

			return importRequest{}, httpserver.ErrInvalidForm
		}

		// mime/multipart keeps only the last segment of a file name, so
		// the header is read here to keep its path.
		_, params, headerErr := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if headerErr != nil {
			return importRequest{}, httpserver.ErrInvalidForm
		}

		switch params["name"] {
		case "parentId":
			id, idErr := xid.FromString(string(data))
			if idErr != nil {
				return importRequest{}, httpserver.ErrInvalidForm
			}

			req.parentID = null.ValueFrom(id)
		case "file":
			files = append(files, markdown.Source{Path: params["filename"], Data: data})
		}
	}

	req.upload, err = markdown.ReadUpload(files)

	return req, err
}

// ContentChecker checks document content against the editor schema.
//
//go:generate ../../../../scripts/codegen/mock -t internal ContentChecker content_checker
type ContentChecker interface {
	// CheckDocuments should return an error naming the first document the
	// editor schema refuses.
	CheckDocuments(ctx context.Context, docs []documentCore.RootBlock) error
}
