// Package calendar answers questions about days in an organization's own time zone.
package calendar

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/calendar/store"
)

// RequireNotFuture refuses a day that has not begun yet where the organization is.
func RequireNotFuture(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, field string, day time.Time) error {
	future, err := store.New(tx).IsFuture(ctx, store.IsFutureParams{Day: day, OrganizationID: organizationID})
	if err != nil {
		return fmt.Errorf("compare %s with today: %w", field, err)
	}
	if future {
		return apperr.Invalid(apperr.Field{Field: field, Message: "must not be in the future"})
	}
	return nil
}
