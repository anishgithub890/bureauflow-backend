// Package patch merges the fields a client sent into the values that are stored.
package patch

import (
	"strings"
	"time"

	"github.com/oapi-codegen/nullable"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"bureauflow/internal/platform/apperr"
)

// Or returns the new value, or the current one if the field was not sent.
func Or[T any](change *T, current T) T {
	if change == nil {
		return current
	}
	return *change
}

// Text is Or for optional text. Surrounding spaces are removed; empty text clears it.
func Text(change *string, current string) string { return strings.TrimSpace(Or(change, current)) }

// Required is Or for text that must not become blank.
func Required(field string, change *string, current string) (string, error) {
	if change == nil {
		return current, nil
	}
	return apperr.RequiredText(field, *change)
}

// Date is Or for an optional date that null removes.
func Date(change nullable.Nullable[openapi_types.Date], current *time.Time) *time.Time {
	if !change.IsSpecified() {
		return current
	}
	date, err := change.Get()
	if err != nil { // the only error is null
		return nil
	}
	return &date.Time
}
