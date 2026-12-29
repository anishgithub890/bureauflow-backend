package organization

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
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
)

const (
	invitationLifetime = 7 * 24 * time.Hour
	tokenBytes         = 32
	cleanupTimeout     = 5 * time.Second
)

// Invitation offers membership to an email address.
type Invitation struct {
	ID        uuid.UUID
	Email     string
	Roles     []authorization.Role
	ExpiresAt time.Time
}

// Invite emails a single-use link. A new invitation replaces an open one for the address.
func (s *Service) Invite(ctx context.Context, scope database.Scope, email string, roles []authorization.Role) (view store.ListInvitationsRow, err error) {
	if err := authorization.CheckCombination(roles); err != nil {
		return view, err
	}
	token, hash := newToken()
	ids, err := newIDs(1)
	if err != nil {
		return view, err
	}
	invitation := Invitation{
		ID: ids[0], Email: strings.ToLower(strings.TrimSpace(email)), Roles: roles,
		ExpiresAt: time.Now().UTC().Add(invitationLifetime).Truncate(time.Microsecond),
	}
	var organizationName string
	err = s.doLocked(ctx, scope, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		organization, err := store.New(tx).GetOrganization(ctx, scope.OrganizationID)
		if err != nil {
			return fmt.Errorf("load organization: %w", err)
		}
		organizationName = organization.Name
		if err := insertInvitation(ctx, tx, scope, invitation, hash); err != nil {
			return err
		}
		view, err = openInvitation(ctx, tx, scope.OrganizationID, invitation.ID)
		return err
	})
	if err != nil {
		return view, err
	}

	// The email goes out after the commit, so the token exists nowhere but in the email. If
	// sending fails nobody holds the token, so the invitation is withdrawn.
	if err := s.mailer.Send(ctx, s.invitationEmail(organizationName, invitation, token)); err != nil {
		return view, errors.Join(
			apperr.Unavailable("The invitation email could not be sent. Please try again."),
			err, s.withdraw(ctx, scope, invitation.ID))
	}
	return view, nil
}

func insertInvitation(ctx context.Context, tx pgx.Tx, scope database.Scope, invitation Invitation, hash []byte) error {
	queries := store.New(tx)
	exists, err := queries.ActiveMemberWithEmailExists(ctx, store.ActiveMemberWithEmailExistsParams{
		OrganizationID: scope.OrganizationID, Email: invitation.Email,
	})
	if err != nil {
		return fmt.Errorf("look for existing member: %w", err)
	}
	if exists {
		return apperr.Conflict("duplicate", "This person is already a member.")
	}
	err = queries.RevokeOpenInvitations(ctx, store.RevokeOpenInvitationsParams{
		OrganizationID: scope.OrganizationID, Email: invitation.Email,
	})
	if err != nil {
		return fmt.Errorf("replace open invitation: %w", err)
	}
	err = queries.InsertInvitation(ctx, store.InsertInvitationParams{
		ID: invitation.ID, OrganizationID: scope.OrganizationID, Email: invitation.Email,
		TokenHash: hash, ExpiresAt: invitation.ExpiresAt, InvitedBy: scope.UserID,
	})
	if err != nil {
		return fmt.Errorf("create invitation: %w", err)
	}
	inserted, err := queries.InsertInvitationRoles(ctx, store.InsertInvitationRolesParams{
		InvitationID: invitation.ID, OrganizationID: scope.OrganizationID, Keys: authorization.Keys(invitation.Roles),
	})
	if err != nil {
		return fmt.Errorf("add invitation roles: %w", err)
	}
	if inserted != int64(len(invitation.Roles)) {
		return fmt.Errorf("add invitation roles: expected %d, added %d", len(invitation.Roles), inserted)
	}
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "invitation.create",
		EntityType: "invitation", EntityID: invitation.ID, After: map[string]any{"roles": invitation.Roles},
	})
}

func (s *Service) withdraw(ctx context.Context, scope database.Scope, invitationID uuid.UUID) error {
	// The request may already be cancelled, but the invitation must still go.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	return s.db.InTenantTx(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
		err := store.New(tx).RevokeInvitation(ctx, store.RevokeInvitationParams{
			OrganizationID: scope.OrganizationID, ID: invitationID,
		})
		if err != nil {
			return fmt.Errorf("withdraw invitation: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "invitation.withdraw",
			EntityType: "invitation", EntityID: invitationID, After: map[string]any{"reason": "email not sent"},
		})
	})
}

// Accept joins the organization behind a token. Every reason the token cannot be used
// gives the same answer, so nothing can be learned by guessing.
func (s *Service) Accept(ctx context.Context, principal identity.Principal, token string) (Organization, error) {
	if !principal.EmailVerified {
		return Organization{}, apperr.NotFound()
	}
	hash := hashToken(token)
	organizationID, err := s.organizationOf(ctx, hash)
	if err != nil {
		return Organization{}, err
	}
	var joined Organization
	err = s.db.InTenantTx(ctx, principal.Scope(organizationID), func(ctx context.Context, tx pgx.Tx) error {
		queries := store.New(tx)
		if _, err := queries.LockOrganization(ctx, organizationID); err != nil {
			return fmt.Errorf("lock organization: %w", err)
		}
		invitation, err := queries.LockOpenInvitation(ctx, store.LockOpenInvitationParams{
			OrganizationID: organizationID, TokenHash: hash,
		})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && invitation.Email != principal.Email) {
			return apperr.NotFound()
		}
		if err != nil {
			return fmt.Errorf("load invitation: %w", err)
		}
		if err := s.requireInviterStillAdmin(ctx, tx, organizationID, invitation.InvitedBy); err != nil {
			return err
		}
		if err := s.join(ctx, tx, organizationID, principal.UserID, invitation); err != nil {
			return err
		}
		row, err := queries.GetOrganization(ctx, organizationID)
		joined = Organization(row)
		return err
	})
	if err != nil {
		return Organization{}, err
	}
	return joined, nil
}

func (s *Service) organizationOf(ctx context.Context, hash []byte) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		id, err = store.New(tx).InvitationOrganization(ctx, hash)
		return err
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("find invitation: %w", err)
	}
	if id == uuid.Nil {
		return uuid.Nil, apperr.NotFound()
	}
	return id, nil
}

// requireInviterStillAdmin stops a removed admin from returning through an invitation
// they sent earlier. It also fails if the organization has been suspended.
func (s *Service) requireInviterStillAdmin(ctx context.Context, tx pgx.Tx, organizationID, inviterID uuid.UUID) error {
	inviter, err := s.guard.Load(ctx, tx, database.Scope{OrganizationID: organizationID, UserID: inviterID})
	if err != nil {
		return err
	}
	if inviter.Require(authorization.MemberManage) != nil {
		return apperr.NotFound()
	}
	return nil
}

func (s *Service) join(ctx context.Context, tx pgx.Tx, organizationID, userID uuid.UUID, invitation store.LockOpenInvitationRow) error {
	queries := store.New(tx)
	membershipID, err := activateMembership(ctx, queries, organizationID, userID)
	if err != nil {
		return err
	}
	keys, err := queries.InvitationRoleKeys(ctx, store.InvitationRoleKeysParams{
		OrganizationID: organizationID, InvitationID: invitation.ID,
	})
	if err != nil {
		return fmt.Errorf("load invitation roles: %w", err)
	}
	roles := make([]authorization.Role, len(keys))
	for i, key := range keys {
		roles[i] = authorization.Role(key)
	}
	if err := authorization.SetRoles(ctx, tx, organizationID, membershipID, invitation.InvitedBy, roles); err != nil {
		return err
	}
	err = queries.AcceptInvitation(ctx, store.AcceptInvitationParams{OrganizationID: organizationID, ID: invitation.ID})
	if err != nil {
		return fmt.Errorf("close invitation: %w", err)
	}
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: organizationID, ActorID: userID, Action: "member.join",
		EntityType: "member", EntityID: membershipID,
		After: map[string]any{"roles": roles, "invitation_id": invitation.ID},
	})
}

// activateMembership creates a membership or restores a revoked one.
func activateMembership(ctx context.Context, queries *store.Queries, organizationID, userID uuid.UUID) (uuid.UUID, error) {
	existing, err := queries.MembershipByUser(ctx, store.MembershipByUserParams{OrganizationID: organizationID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		ids, err := newIDs(1)
		if err != nil {
			return uuid.Nil, err
		}
		err = queries.InsertMembership(ctx, store.InsertMembershipParams{ID: ids[0], OrganizationID: organizationID, UserID: userID})
		if err != nil {
			return uuid.Nil, fmt.Errorf("create membership: %w", err)
		}
		return ids[0], nil
	}
	if err != nil {
		return uuid.Nil, fmt.Errorf("look for membership: %w", err)
	}
	if existing.Status == statusActive {
		return uuid.Nil, apperr.Conflict("duplicate", "You are already a member of this organization.")
	}
	err = queries.SetMembershipStatus(ctx, store.SetMembershipStatusParams{
		Status: statusActive, OrganizationID: organizationID, ID: existing.ID,
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("restore membership: %w", err)
	}
	return existing.ID, nil
}

func (s *Service) invitationEmail(organizationName string, invitation Invitation, token string) mail.Message {
	// The token sits after "#", which browsers do not send to servers or other sites.
	return mail.Message{
		To:      invitation.Email,
		Subject: "You are invited to BureauFlow",
		Text: fmt.Sprintf("You are invited to join %q on BureauFlow.\n\nAccept the invitation:\n%s/invitations/accept#token=%s\n\n"+
			"The link works once and expires on %s (UTC). If you did not expect this email, ignore it.\n",
			organizationName, s.webBaseURL, token, invitation.ExpiresAt.Format("2 January 2006 15:04")),
	}
}

func newToken() (token string, hash []byte) {
	raw := make([]byte, tokenBytes)
	_, _ = rand.Read(raw) // never fails: crypto/rand aborts the program instead
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, hashToken(token)
}

// hashToken needs no salt or slow hash: the token already holds 256 random bits.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
