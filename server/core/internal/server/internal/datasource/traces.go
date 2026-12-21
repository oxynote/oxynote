package datasource

import (
	"net/http"
	"strings"

	"github.com/oxynote/oxynote/server/core/internal/datasource/processor"
	"github.com/oxynote/oxynote/server/core/internal/server/internal/auth"
	"github.com/oxynote/oxynote/server/core/internal/variable"
	"github.com/oxynote/oxynote/server/core/pkg/httpserver"
)

// FetchDataSourceTraces handles listing the traces a trace query matches in
// a window, newest first.
func (h *Handler) FetchDataSourceTraces(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "dataSourceId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	ds, err := h.db.FetchDataSource(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	query := r.URL.Query().Get("q")
	if strings.TrimSpace(query) == "" {
		httpserver.RespondError(h.log, w, ErrQueryRequired)
		return
	}

	tr, err := processor.ParseTimeRange(false, r.URL.Query())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	qq, err := h.substitute(r, session, ds.Type, query)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	client, err := h.runners.Runner(*ds).Traces(r.Context())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	res, err := client.SearchTraces(r.Context(), qq[0], *tr)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, res, http.StatusOK)
}

// FetchDataSourceTrace handles reading one trace. Its ID may be a variable.
func (h *Handler) FetchDataSourceTrace(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "dataSourceId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	param, err := httpserver.ExtractTextParam(r, "traceId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	values, err := h.values(r, session, param)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	traceID, err := processor.ParseTraceID(variable.SubstituteRaw(values, param))
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	ds, err := h.db.FetchDataSource(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	client, err := h.runners.Runner(*ds).Traces(r.Context())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	res, err := client.Trace(r.Context(), traceID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, res, http.StatusOK)
}

// FetchDataSourceTraceFields handles listing the field names the spans of a
// window carry, narrowed by an optional trace query.
func (h *Handler) FetchDataSourceTraceFields(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "dataSourceId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	ds, err := h.db.FetchDataSource(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tr, err := processor.ParseTimeRange(false, r.URL.Query())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	qq, err := h.substitute(r, session, ds.Type, r.URL.Query().Get("q"))
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	client, err := h.runners.Runner(*ds).Traces(r.Context())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	res, err := client.TraceFields(r.Context(), qq[0], *tr)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, res, http.StatusOK)
}

// FetchDataSourceTraceFieldValues handles listing the values one field takes
// in the spans of a window, narrowed by an optional trace query.
func (h *Handler) FetchDataSourceTraceFieldValues(w http.ResponseWriter, r *http.Request) {
	session, ok := auth.RequireSession(h.log, w, r)
	if !ok {
		return
	}

	id, err := httpserver.ExtractNamedID(r, "dataSourceId")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	field, err := httpserver.ExtractTextParam(r, "field")
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	ds, err := h.db.FetchDataSource(r.Context(), id, session.ActiveOrganizationID)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	tr, err := processor.ParseTimeRange(false, r.URL.Query())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	qq, err := h.substitute(r, session, ds.Type, r.URL.Query().Get("q"))
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	client, err := h.runners.Runner(*ds).Traces(r.Context())
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	res, err := client.TraceFieldValues(r.Context(), field, qq[0], *tr)
	if err != nil {
		httpserver.RespondError(h.log, w, err)
		return
	}

	httpserver.Respond(h.log, w, res, http.StatusOK)
}
