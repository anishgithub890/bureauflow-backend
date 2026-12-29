package httpserver

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Problem is an RFC 9457 error body. Codes are listed in docs/architecture/LLD.md section 8.
type Problem struct {
	Type    string `json:"type"`
	Title   string `json:"title"`
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Detail  string `json:"detail,omitempty"`
	TraceID string `json:"trace_id"`
}

// WriteProblem sends an error response. Never pass internal error text as detail.
func WriteProblem(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	err := json.NewEncoder(w).Encode(Problem{
		Type:    "about:blank",
		Title:   http.StatusText(status),
		Status:  status,
		Code:    code,
		Detail:  detail,
		TraceID: TraceID(r.Context()),
	})
	if err != nil {
		slog.WarnContext(r.Context(), "write error response", "error", err)
	}
}
