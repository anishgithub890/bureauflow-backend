package app

import (
	"net/http"

	"bureauflow/internal/identity"
	"bureauflow/internal/platform/contract"
	"bureauflow/internal/platform/ratelimit"
)

const (
	generalPerMinute   = 300
	sensitivePerMinute = 10
)

// limitRate counts requests per user. Requests without a valid token never get this far.
func limitRate(limiter *ratelimit.Limiter, writeError contract.ErrorWriter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			principal, err := identity.FromContext(r.Context())
			if err == nil {
				err = limiter.Check(r.Context(), ruleFor(r), principal.UserID.String())
			}
			if err != nil {
				writeError(w, r, err)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ruleFor is stricter for actions that create tenants, send email or test secret tokens.
func ruleFor(r *http.Request) ratelimit.Rule {
	switch r.Method + " " + r.URL.Path {
	case "POST " + BasePath + "/organizations",
		"POST " + BasePath + "/invitations",
		"POST " + BasePath + "/invitations/accept":
		return ratelimit.Rule{Name: "sensitive", PerMinute: sensitivePerMinute, Sensitive: true}
	}
	return ratelimit.Rule{Name: "general", PerMinute: generalPerMinute}
}
