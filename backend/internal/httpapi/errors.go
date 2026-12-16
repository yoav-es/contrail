package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/yoav-es/contrail/backend/internal/cursor"
	"github.com/yoav-es/contrail/backend/internal/model"
)

// endpoint is the shape of every data handler: it reads the request and
// returns either a value to encode as JSON (status 200) or an error. It
// never writes the response itself, so error handling lives in one place.
type endpoint func(r *http.Request) (any, error)

// serve adapts an endpoint to an http.HandlerFunc.
func serve(log *slog.Logger, h endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := h(r)
		if err != nil {
			writeError(w, r, log, err)
			return
		}
		writeJSON(w, http.StatusOK, v)
	}
}

// writeError maps an error to an HTTP status. Services return plain Go
// errors that wrap sentinel values; errors.Is / errors.As look through the
// wrapping, so the services never need to know about HTTP.
func writeError(w http.ResponseWriter, r *http.Request, log *slog.Logger, err error) {
	var pe *paramError
	switch {
	case errors.As(err, &pe):
		writeProblem(w, http.StatusBadRequest, pe.Error())
	case errors.Is(err, cursor.ErrInvalid):
		writeProblem(w, http.StatusBadRequest, "cursor: "+err.Error())
	case errors.Is(err, model.ErrInvalid):
		writeProblem(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, model.ErrNotFound):
		writeProblem(w, http.StatusNotFound, err.Error())
	case errors.Is(err, model.ErrUnavailable):
		writeProblem(w, http.StatusServiceUnavailable, "data is loading, try again shortly")
	case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
		// The client went away; nobody is left to read a response.
		log.InfoContext(r.Context(), "request cancelled by client", "path", r.URL.Path)
	default:
		// Unexpected (database down, bug): log the real error, but don't
		// leak internals to the client.
		log.ErrorContext(r.Context(), "request failed", "path", r.URL.Path, "err", err)
		writeProblem(w, http.StatusInternalServerError, "internal error")
	}
}
