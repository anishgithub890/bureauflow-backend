package organization

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/organization/store"
	"bureauflow/internal/platform/apperr"
)

// Memberships answers questions other modules have about members.
type Memberships struct{}

// ActiveMembership implements authorization.MembershipReader.
func (Memberships) ActiveMembership(ctx context.Context, tx pgx.Tx, organizationID, userID uuid.UUID) (uuid.UUID, error) {
	return store.New(tx).ActiveMembership(ctx, store.ActiveMembershipParams{OrganizationID: organizationID, UserID: userID})
}

// AllActive reports whether every ID belongs to an active member. IDs must be distinct.
func (Memberships) AllActive(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, ids []uuid.UUID) (bool, error) {
	count, err := store.New(tx).CountActiveMembers(ctx, store.CountActiveMembersParams{OrganizationID: organizationID, Ids: ids})
	if err != nil {
		return false, fmt.Errorf("count active members: %w", err)
	}
	return count == int64(len(ids)), nil
}

func loadMember(ctx context.Context, tx pgx.Tx, organizationID, membershipID uuid.UUID) (Member, error) {
	row, err := store.New(tx).MembershipByID(ctx, store.MembershipByIDParams{OrganizationID: organizationID, ID: membershipID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Member{}, apperr.NotFound()
	}
	if err != nil {
		return Member{}, fmt.Errorf("load member: %w", err)
	}
	roles, err := authorization.RolesOf(ctx, tx, organizationID, []uuid.UUID{membershipID})
	if err != nil {
		return Member{}, err
	}
	return Member{MembershipByIDRow: row, Roles: roles[membershipID]}, nil
}
