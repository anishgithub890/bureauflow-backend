package organization

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/organization/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/pagination"
)

// ListInvitations returns one page of the invitations nobody has accepted or revoked.
func (s *Service) ListInvitations(ctx context.Context, scope database.Scope, page pagination.Page) (invitations []store.ListInvitationsRow, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.MemberManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		rows, err := store.New(tx).ListInvitations(ctx, store.ListInvitationsParams{
			OrganizationID: scope.OrganizationID, BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list invitations: %w", err)
		}
		invitations, next, err = pagination.Cut(page, rows, func(i store.ListInvitationsRow) (time.Time, uuid.UUID) { return i.CreatedAt, i.ID })
		return err
	})
	return invitations, next, err
}

// RevokeInvitation makes an invitation unusable. The organization lock keeps it from being
// accepted at the same moment.
func (s *Service) RevokeInvitation(ctx context.Context, scope database.Scope, id uuid.UUID) (invitation store.ListInvitationsRow, err error) {
	err = s.doLocked(ctx, scope, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		if invitation, err = openInvitation(ctx, tx, scope.OrganizationID, id); err != nil {
			return err
		}
		err := store.New(tx).RevokeInvitation(ctx, store.RevokeInvitationParams{OrganizationID: scope.OrganizationID, ID: id})
		if err != nil {
			return fmt.Errorf("revoke invitation: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "invitation.revoke",
			EntityType: "invitation", EntityID: id,
		})
	})
	return invitation, err
}

func openInvitation(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (store.ListInvitationsRow, error) {
	queries := store.New(tx)
	rows, err := queries.ListInvitations(ctx, store.ListInvitationsParams{OrganizationID: organizationID, ID: &id, RowLimit: 1})
	if err != nil {
		return store.ListInvitationsRow{}, fmt.Errorf("load invitation: %w", err)
	}
	if len(rows) == 1 {
		return rows[0], nil
	}
	exists, err := queries.InvitationExists(ctx, store.InvitationExistsParams{OrganizationID: organizationID, ID: id})
	if err != nil {
		return store.ListInvitationsRow{}, fmt.Errorf("look for invitation: %w", err)
	}
	if exists {
		return store.ListInvitationsRow{}, apperr.Conflict("invalid_state", "This invitation has already been accepted or revoked.")
	}
	return store.ListInvitationsRow{}, apperr.NotFound()
}
