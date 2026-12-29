// Package pagination implements keyset pages ordered by creation time and ID, newest first.
package pagination

import (
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"bureauflow/internal/platform/apperr"
)

const (
	defaultLimit = 25
	maxLimit     = 100
)

// Page selects rows after a position. A nil position means the first page.
type Page struct {
	BeforeTime *time.Time
	BeforeID   *uuid.UUID
	limit      int
}

type position struct {
	Time time.Time `json:"t"`
	ID   uuid.UUID `json:"i"`
}

// Parse reads the optional cursor and limit of a request.
func Parse(cursor *string, limit *int) (Page, error) {
	page := Page{limit: defaultLimit}
	if limit != nil {
		page.limit = min(max(*limit, 1), maxLimit)
	}
	if cursor == nil || *cursor == "" {
		return page, nil
	}
	var pos position
	raw, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err != nil || json.Unmarshal(raw, &pos) != nil {
		return Page{}, apperr.Malformed("The cursor is not valid.")
	}
	page.BeforeTime, page.BeforeID = &pos.Time, &pos.ID
	return page, nil
}

// RowLimit asks for one extra row, which shows whether another page exists.
func (p Page) RowLimit() int32 { return int32(p.limit) + 1 } //nolint:gosec // limit is at most maxLimit

// Cut drops the extra row and returns the cursor of the next page, or nil on the last one.
func Cut[T any](page Page, rows []T, key func(T) (time.Time, uuid.UUID)) ([]T, *string, error) {
	if len(rows) <= page.limit {
		return rows, nil, nil
	}
	rows = rows[:page.limit]
	at, id := key(rows[len(rows)-1])
	raw, err := json.Marshal(position{Time: at, ID: id})
	if err != nil {
		return nil, nil, err
	}
	next := base64.RawURLEncoding.EncodeToString(raw)
	return rows, &next, nil
}
