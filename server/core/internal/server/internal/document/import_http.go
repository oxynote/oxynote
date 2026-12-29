package document

import (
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
	documentCore "github.com/oxynote/oxynote/server/core/internal/document"
	documentMan "github.com/oxynote/oxynote/server/core/internal/document/manager"
	"github.com/oxynote/oxynote/server/core/internal/document/markdown"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
	"github.com/oxynote/oxynote/server/core/pkg/timeutil"
	"github.com/rs/xid"
)

// _uploadTimeout bounds the reading of an import upload. The server stops
// reading any request after a minute, but a large upload on a slow link
// takes longer.
const _uploadTimeout = 10 * time.Minute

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

	inp, err := readImport(w, r, spool)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	imp, err := h.documentMan.ImportDocuments(r.Context(), documentCore.UserActor(session.UserID), session.ActiveOrganizationID, inp)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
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
			DocumentID: imp.Documents[0].ID,
			Pages:      len(imp.Documents),
			Losses:     imp.Report.Losses,
			Skipped:    imp.Report.Skipped,
		},
		http.StatusCreated,
		httpserver.LocationHeader(path.Join(path.Dir(r.URL.Path), imp.Documents[0].ID.String())),
	)
}

// readImport reads an import request: optional parentId and name fields,
// and one or more file parts, each named by its path inside the import. The files
// are written to spool, one after another.
func readImport(w http.ResponseWriter, r *http.Request, spool *os.File) (documentMan.ImportInput, error) {
	var (
		inp    documentMan.ImportInput
		parts  []markdown.Part
		offset int64
	)

	r.Body = http.MaxBytesReader(w, r.Body, markdown.MaxUploadBytes)

	reader, err := r.MultipartReader()
	if err != nil {
		return documentMan.ImportInput{}, httpserver.ErrInvalidForm
	}

	for {
		part, partErr := reader.NextPart()
		if partErr != nil {
			if errors.Is(partErr, io.EOF) {
				break
			}

			return documentMan.ImportInput{}, uploadError(partErr)
		}

		// mime/multipart keeps only the last segment of a file name, so
		// the header is read here to keep its path.
		_, params, headerErr := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if headerErr != nil {
			return documentMan.ImportInput{}, httpserver.ErrInvalidForm
		}

		switch params["name"] {
		case "parentId":
			value, readErr := io.ReadAll(part)
			if readErr != nil {
				return documentMan.ImportInput{}, uploadError(readErr)
			}

			id, idErr := xid.FromString(string(value))
			if idErr != nil {
				return documentMan.ImportInput{}, httpserver.ErrInvalidForm
			}

			inp.ParentID = null.ValueFrom(id)
		case "name":
			value, readErr := io.ReadAll(part)
			if readErr != nil {
				return documentMan.ImportInput{}, uploadError(readErr)
			}

			inp.Name = string(value)
		case "file":
			size, copyErr := io.Copy(spool, part)
			if copyErr != nil {
				return documentMan.ImportInput{}, uploadError(copyErr)
			}

			parts = append(parts, markdown.Part{Path: params["filename"], Offset: offset, Size: size})
			offset += size
		}
	}

	inp.Upload, err = markdown.ReadUpload(spool, parts)

	return inp, err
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
