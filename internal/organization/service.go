// Package organization manages tenants, their members and invitations.
package organization

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/identity"
	"bureauflow/internal/organization/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/mail"
	"bureauflow/internal/platform/pagination"
)

const (
	statusActive  = "ACTIVE"
	statusRevoked = "REVOKED"

	slugConstraint = "organizations_slug_key"
)

// Mailer sends an email.
type Mailer interface {
	Send(ctx context.Context, message mail.Message) error
}

// RevocationHook lets another module clean up when a member loses access.
type RevocationHook interface {
	OnMemberRevoked(ctx context.Context, tx pgx.Tx, organizationID, membershipID uuid.UUID) error
}

// TenantSeeder lets another module prepare a new organization.
type TenantSeeder interface {
	SeedTenant(ctx context.Context, tx pgx.Tx, scope database.Scope) error
}

// Organization is a tenant.
type Organization struct {
	ID         uuid.UUID
	Name, Slug string
}

// Member is a user's membership in one organization.
type Member struct {
	store.MembershipByIDRow
	Roles []authorization.Role
}

// Service implements the use cases of this module.
type Service struct {
	db         *database.DB
	guard      *authorization.Guard
	mailer     Mailer
	onRevoked  RevocationHook
	seeder     TenantSeeder
	webBaseURL string
}

// NewService returns a Service. webBaseURL is where invitation links point.
func NewService(db *database.DB, guard *authorization.Guard, mailer Mailer, onRevoked RevocationHook, seeder TenantSeeder, webBaseURL string) *Service {
	return &Service{db: db, guard: guard, mailer: mailer, onRevoked: onRevoked, seeder: seeder, webBaseURL: webBaseURL}
}

// Mine lists the organizations a user can act in.
func (s *Service) Mine(ctx context.Context, userID uuid.UUID) ([]Organization, error) {
	var mine []Organization
	err := s.db.InUserTx(ctx, userID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := store.New(tx).MyOrganizations(ctx, userID)
		if err != nil {
			return fmt.Errorf("list own organizations: %w", err)
		}
		mine = make([]Organization, len(rows))
		for i, row := range rows {
			mine[i] = Organization(row)
		}
		return nil
	})
	return mine, err
}

// Create makes a new organization with the caller as its first tenant admin.
func (s *Service) Create(ctx context.Context, principal identity.Principal, name, slug string) (Organization, error) {
	if !principal.EmailVerified {
		return Organization{}, &apperr.Error{
			Status: http.StatusForbidden, Code: "email_not_verified", Detail: "Verify your email address first.",
		}
	}
	name, err := apperr.RequiredText("name", name)
	if err != nil {
		return Organization{}, err
	}
	ids, err := newIDs(2)
	if err != nil {
		return Organization{}, err
	}
	created, membershipID := Organization{ID: ids[0], Name: name, Slug: slug}, ids[1]

	// No Guard here: there is no membership to check until this transaction creates it.
	err = s.db.InTenantTx(ctx, principal.Scope(created.ID), func(ctx context.Context, tx pgx.Tx) error {
		queries := store.New(tx)
		err := queries.InsertOrganization(ctx, store.InsertOrganizationParams(created))
		if database.IsUniqueViolation(err, slugConstraint) {
			return apperr.Conflict("duplicate", "This short name is already taken.")
		}
		if err != nil {
			return fmt.Errorf("create organization: %w", err)
		}
		if err := authorization.SeedRoles(ctx, tx, created.ID); err != nil {
			return err
		}
		err = queries.InsertMembership(ctx, store.InsertMembershipParams{
			ID: membershipID, OrganizationID: created.ID, UserID: principal.UserID,
		})
		if err != nil {
			return fmt.Errorf("create first membership: %w", err)
		}
		admin := []authorization.Role{authorization.TenantAdmin}
		if err := authorization.SetRoles(ctx, tx, created.ID, membershipID, principal.UserID, admin); err != nil {
			return err
		}
		if err := s.seeder.SeedTenant(ctx, tx, principal.Scope(created.ID)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: created.ID, ActorID: principal.UserID, Action: "organization.create",
			EntityType: "organization", EntityID: created.ID, After: map[string]any{"name": name, "slug": slug},
		})
	})
	if err != nil {
		return Organization{}, err
	}
	return created, nil
}

// ListMembers returns one page of members, including revoked ones.
func (s *Service) ListMembers(ctx context.Context, scope database.Scope, page pagination.Page) (members []Member, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.MemberManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		rows, err := store.New(tx).ListMemberships(ctx, store.ListMembershipsParams{
			OrganizationID: scope.OrganizationID, BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list members: %w", err)
		}
		ids := make([]uuid.UUID, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		roles, err := authorization.RolesOf(ctx, tx, scope.OrganizationID, ids)
		if err != nil {
			return err
		}
		all := make([]Member, len(rows))
		for i, row := range rows {
			all[i] = Member{MembershipByIDRow: store.MembershipByIDRow(row), Roles: roles[row.ID]}
		}
		members, next, err = pagination.Cut(page, all, func(m Member) (time.Time, uuid.UUID) { return m.CreatedAt, m.ID })
		return err
	})
	return members, next, err
}

// SetRoles replaces a member's roles.
func (s *Service) SetRoles(ctx context.Context, scope database.Scope, membershipID uuid.UUID, roles []authorization.Role) (Member, error) {
	return s.changeMember(ctx, scope, membershipID, func(ctx context.Context, tx pgx.Tx, member Member) error {
		if err := authorization.SetRoles(ctx, tx, scope.OrganizationID, member.ID, scope.UserID, roles); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "member.set_roles",
			EntityType: "member", EntityID: member.ID,
			Before: map[string]any{"roles": member.Roles}, After: map[string]any{"roles": roles},
		})
	})
}

// Revoke ends a membership at once. Its roles and project assignments are removed, so a
// later invitation starts from nothing.
func (s *Service) Revoke(ctx context.Context, scope database.Scope, membershipID uuid.UUID) (Member, error) {
	return s.changeMember(ctx, scope, membershipID, func(ctx context.Context, tx pgx.Tx, member Member) error {
		err := store.New(tx).SetMembershipStatus(ctx, store.SetMembershipStatusParams{
			Status: statusRevoked, OrganizationID: scope.OrganizationID, ID: member.ID,
		})
		if err != nil {
			return fmt.Errorf("revoke membership: %w", err)
		}
		if err := authorization.ClearRoles(ctx, tx, scope.OrganizationID, member.ID); err != nil {
			return err
		}
		if err := s.onRevoked.OnMemberRevoked(ctx, tx, scope.OrganizationID, member.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "member.revoke",
			EntityType: "member", EntityID: member.ID, Before: map[string]any{"roles": member.Roles},
		})
	})
}

// changeMember runs change on another active member. Nobody can change themselves, and the
// caller is still an admin at that moment, so an organization always keeps an admin.
func (s *Service) changeMember(
	ctx context.Context, scope database.Scope, membershipID uuid.UUID,
	change func(ctx context.Context, tx pgx.Tx, member Member) error,
) (changed Member, err error) {
	err = s.doLocked(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		member, err := loadMember(ctx, tx, scope.OrganizationID, membershipID)
		if err != nil {
			return err
		}
		if member.ID == actor.MembershipID {
			return apperr.Forbidden("You cannot change your own membership.")
		}
		if member.Status != statusActive {
			return apperr.Conflict("invalid_state", "This member no longer has access.")
		}
		if err := change(ctx, tx, member); err != nil {
			return err
		}
		changed, err = loadMember(ctx, tx, scope.OrganizationID, membershipID)
		return err
	})
	return changed, err
}

// doLocked runs membership changes one at a time per organization. Permissions are read
// again after waiting for the lock: two admins removing each other must not both succeed.
func (s *Service) doLocked(ctx context.Context, scope database.Scope, work authorization.Work) error {
	return s.guard.Do(ctx, scope, authorization.MemberManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		if _, err := store.New(tx).LockOrganization(ctx, scope.OrganizationID); err != nil {
			return fmt.Errorf("lock organization: %w", err)
		}
		actor, err := s.guard.Load(ctx, tx, scope)
		if err != nil {
			return err
		}
		if err := actor.Require(authorization.MemberManage); err != nil {
			return err
		}
		return work(ctx, tx, actor)
	})
}

func newIDs(count int) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, count)
	for i := range ids {
		id, err := uuid.NewV7()
		if err != nil {
			return nil, fmt.Errorf("create ID: %w", err)
		}
		ids[i] = id
	}
	return ids, nil
}
