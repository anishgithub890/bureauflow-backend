// Package apperr defines errors that are safe to show to API clients.
package apperr

import (
	"net/http"
	"strings"
)

// Field describes one invalid input field.
type Field struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Error is an expected failure. Codes are listed in docs/architecture/LLD.md section 8.
type Error struct {
	Status int
	Code   string
	Detail string
	Fields []Field

	// Amounts in fils that explain budget_exceeded. AvailableMinor is only for callers
	// who may read the budget.
	ShortfallMinor, AvailableMinor *int64
}

func (e *Error) Error() string { return e.Code + ": " + e.Detail }

// NotFound also covers resources that exist but are not visible to the caller.
func NotFound() *Error {
	return &Error{Status: http.StatusNotFound, Code: "not_found"}
}

// Forbidden means the caller lacks a permission.
func Forbidden(detail string) *Error {
	return &Error{Status: http.StatusForbidden, Code: "forbidden", Detail: detail}
}

// SeparationOfDuties refuses a second step to the person who did the first one.
func SeparationOfDuties(detail string) *Error {
	return &Error{Status: http.StatusForbidden, Code: "separation_of_duties", Detail: detail}
}

// Unauthenticated means there is no usable access token.
func Unauthenticated() *Error {
	return &Error{Status: http.StatusUnauthorized, Code: "unauthenticated"}
}

// Conflict means the request clashes with the current state.
func Conflict(code, detail string) *Error {
	return &Error{Status: http.StatusConflict, Code: code, Detail: detail}
}

// Unavailable means the caller may try again later.
func Unavailable(detail string) *Error {
	return &Error{Status: http.StatusServiceUnavailable, Code: "temporarily_unavailable", Detail: detail}
}

// Malformed means the request could not be understood.
func Malformed(detail string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: "malformed_request", Detail: detail}
}

// Invalid means one or more fields break a rule.
func Invalid(fields ...Field) *Error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: "validation_failed", Fields: fields}
}

// Rule means the request is well-formed but a business rule refuses it.
func Rule(code, detail string) *Error {
	return &Error{Status: http.StatusUnprocessableEntity, Code: code, Detail: detail}
}

// RequiredText trims value and refuses text that is only spaces.
func RequiredText(field, value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", Invalid(Field{Field: field, Message: "must not be blank"})
	}
	return trimmed, nil
}
