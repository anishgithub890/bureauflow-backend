package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/ratelimit"
)

const dataExceptionClass = "22"

// Problem is an RFC 9457 error body. Codes are listed in docs/architecture/LLD.md section 8.
type Problem struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
	TraceID string `json:"trace_id"`

	Errors         []apperr.Field `json:"errors,omitempty"`
	ShortfallMinor *int64         `json:"shortfall_minor,omitempty"`
	AvailableMinor *int64         `json:"available_minor,omitempty"`
}

// WriteProblem sends an error response. Never pass internal error text as detail.
func WriteProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	writeProblem(w, r, &apperr.Error{Status: status, Code: code, Detail: detail})
}

// WriteError maps any error to a response. Unexpected ones are logged and hidden.
func WriteError(logger *slog.Logger) func(w http.ResponseWriter, r *http.Request, err error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		var expected *apperr.Error
		var limited *ratelimit.Limited
		switch {
		case errors.As(err, &expected):
			if expected.Status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", "Bearer")
			}
			if expected.Status >= http.StatusInternalServerError {
				logger.WarnContext(r.Context(), "request gave up", "trace_id", TraceID(r.Context()), "error", err)
			}
			writeProblem(w, r, expected)
		case errors.As(err, &limited):
			w.Header().Set("Retry-After", strconv.Itoa(limited.Seconds()))
			WriteProblem(w, r, http.StatusTooManyRequests, "rate_limited", "")
		case strings.HasPrefix(database.SQLState(err), dataExceptionClass):
			// Text PostgreSQL cannot store, such as a NUL character.
			WriteProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "A value contains characters that are not allowed.")
		case errors.Is(err, database.ErrBusy), errors.Is(err, context.DeadlineExceeded):
			logger.WarnContext(r.Context(), "request gave up", "trace_id", TraceID(r.Context()), "error", err)
			WriteProblem(w, r, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		default:
			logger.ErrorContext(r.Context(), "request failed", "trace_id", TraceID(r.Context()), "error", err)
			WriteProblem(w, r, http.StatusInternalServerError, "internal_error", "")
		}
	}
}

func writeProblem(w http.ResponseWriter, r *http.Request, e *apperr.Error) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(e.Status)
	err := json.NewEncoder(w).Encode(Problem{
		Type:    "about:blank",
		Title:   http.StatusText(e.Status),
		Status:  e.Status,
		Code:    e.Code,
		Detail:  e.Detail,
		TraceID: TraceID(r.Context()),
		Errors:  e.Fields,

		ShortfallMinor: e.ShortfallMinor, AvailableMinor: e.AvailableMinor,
	})
	if err != nil {
		slog.WarnContext(r.Context(), "write error response", "error", err)
	}
}
