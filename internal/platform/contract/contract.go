// Package contract checks requests against the OpenAPI document, so its limits and
// patterns are enforced without being repeated in Go.
package contract

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"bureauflow/internal/platform/apperr"
)

// ErrorWriter sends an error response.
type ErrorWriter func(w http.ResponseWriter, r *http.Request, err error)

// Validate refuses requests that do not follow spec. Paths it does not
// describe are not found; methods it does not describe are left to the router.
func Validate(spec *openapi3.T, basePath string, writeError ErrorWriter) (func(http.Handler) http.Handler, error) {
	local := *spec
	local.Servers = openapi3.Servers{{URL: basePath}}
	router, err := gorillamux.NewRouter(&local)
	if err != nil {
		return nil, fmt.Errorf("load API contract: %w", err)
	}
	options := &openapi3filter.Options{MultiError: true, AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			route, params, err := router.FindRoute(r)
			if errors.Is(err, routers.ErrPathNotFound) {
				writeError(w, r, apperr.NotFound())
				return
			}
			if err != nil {
				next.ServeHTTP(w, r)
				return
			}
			err = openapi3filter.ValidateRequest(r.Context(), &openapi3filter.RequestValidationInput{
				Request: r, PathParams: params, Route: route, Options: options,
			})
			if err != nil {
				writeError(w, r, translate(err))
				return
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}

// translate keeps field names and rules but never echoes the submitted values.
func translate(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &apperr.Error{Status: http.StatusRequestEntityTooLarge, Code: "payload_too_large"}
	}
	fields := bodyFields(err)
	if len(fields) > 0 {
		return apperr.Invalid(fields...)
	}
	var request *openapi3filter.RequestError
	if errors.As(err, &request) && request.Parameter != nil {
		return apperr.Malformed(fmt.Sprintf("The %s parameter %q is missing or not valid.", request.Parameter.In, request.Parameter.Name))
	}
	return apperr.Malformed("The request body is missing or not valid JSON.")
}

func bodyFields(err error) []apperr.Field {
	switch e := err.(type) { //nolint:errorlint // walks the tree of errors itself
	case openapi3.MultiError:
		var fields []apperr.Field
		for _, inner := range e {
			fields = append(fields, bodyFields(inner)...)
		}
		return fields
	case *openapi3filter.RequestError:
		if e.Parameter != nil {
			return nil
		}
		return bodyFields(e.Err)
	case *openapi3.SchemaError:
		if inner := bodyFields(e.Origin); len(inner) > 0 {
			return inner
		}
		return []apperr.Field{{Field: strings.Join(e.JSONPointer(), "."), Message: e.Reason}}
	default:
		return nil
	}
}
