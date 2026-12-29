// Package authorization decides what a member may do. Its Guard is the only way for a use
// case to open a tenant transaction, so a membership check cannot be forgotten.
package authorization

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
)

// MembershipReader finds the caller's active membership in an active organization, or
// returns pgx.ErrNoRows. The organization module implements it.
type MembershipReader interface {
	ActiveMembership(ctx context.Context, tx pgx.Tx, organizationID, userID uuid.UUID) (uuid.UUID, error)
}

// Actor is a verified member together with their current permissions.
type Actor struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	MembershipID   uuid.UUID
	grants         map[Permission]Reach
}

// Can reports whether the actor holds the permission at any reach.
func (a Actor) Can(permission Permission) bool {
	_, ok := a.grants[permission]
	return ok
}

// OwnOnly reports whether the permission covers nothing beyond the actor's own documents.
func (a Actor) OwnOnly(permission Permission) bool { return a.grants[permission] == Own }

// Grant is one permission and how far it extends.
type Grant struct {
	Permission Permission
	Reach      Reach
}

// Grants lists everything the actor may do, ordered by permission.
func (a Actor) Grants() []Grant {
	grants := make([]Grant, 0, len(a.grants))
	for _, permission := range slices.Sorted(maps.Keys(a.grants)) {
		grants = append(grants, Grant{Permission: permission, Reach: a.grants[permission]})
	}
	return grants
}

// Require returns a forbidden error unless the actor holds the permission.
func (a Actor) Require(permission Permission) error {
	if !a.Can(permission) {
		return apperr.Forbidden("Your roles do not allow this action.")
	}
	return nil
}

// AssignedTo returns the membership whose projects limit the actor's view, or nil if the
// permission covers every project.
func (a Actor) AssignedTo(permission Permission) *uuid.UUID {
	if a.grants[permission] == Org {
		return nil
	}
	return &a.MembershipID
}

// Work is a use case running for a verified member.
type Work func(ctx context.Context, tx pgx.Tx, actor Actor) error

// Guard opens transactions for verified members only.
type Guard struct {
	db      *database.DB
	members MembershipReader
}

// NewGuard returns a Guard.
func NewGuard(db *database.DB, members MembershipReader) *Guard {
	return &Guard{db: db, members: members}
}

// Do runs work if the user is an active member holding permission.
func (g *Guard) Do(ctx context.Context, scope database.Scope, permission Permission, work Work) error {
	return g.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor Actor) error {
		if err := actor.Require(permission); err != nil {
			return err
		}
		return work(ctx, tx, actor)
	})
}

// DoAsMember runs work for any active member. Use it only for what every member may see.
func (g *Guard) DoAsMember(ctx context.Context, scope database.Scope, work Work) error {
	return g.db.InTenantTx(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		actor, err := g.Load(ctx, tx, scope)
		if err != nil {
			return err
		}
		return work(ctx, tx, actor)
	})
}

// Load reads a member's current permissions. To someone who is not a member, the
// organization looks as if it did not exist.
func (g *Guard) Load(ctx context.Context, tx pgx.Tx, scope database.Scope) (Actor, error) {
	membershipID, err := g.members.ActiveMembership(ctx, tx, scope.OrganizationID, scope.UserID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Actor{}, apperr.NotFound()
	}
	if err != nil {
		return Actor{}, fmt.Errorf("find membership: %w", err)
	}
	rows, err := store.New(tx).GrantsOf(ctx, store.GrantsOfParams{
		OrganizationID: scope.OrganizationID, MembershipID: membershipID,
	})
	if err != nil {
		return Actor{}, fmt.Errorf("load permissions: %w", err)
	}
	grants := make(map[Permission]Reach, len(rows))
	for _, row := range rows {
		key, reach := Permission(row.PermissionKey), Reach(row.Scope)
		if current, ok := grants[key]; !ok || reach.width() > current.width() {
			grants[key] = reach
		}
	}
	return Actor{
		OrganizationID: scope.OrganizationID, UserID: scope.UserID, MembershipID: membershipID, grants: grants,
	}, nil
}
