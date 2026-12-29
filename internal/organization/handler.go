package organization

import (
	"context"

	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
	"bureauflow/internal/organization/store"
	"bureauflow/internal/platform/pagination"
)

// Handler maps HTTP requests to the Service.
type Handler struct{ service *Service }

// NewHandler returns a Handler.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// GetMe implements openapi.StrictServerInterface.
func (h *Handler) GetMe(ctx context.Context, _ openapi.GetMeRequestObject) (openapi.GetMeResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	mine, err := h.service.Mine(ctx, principal.UserID)
	if err != nil {
		return nil, err
	}
	organizations := make([]openapi.Organization, len(mine))
	for i, organization := range mine {
		organizations[i] = toOrganization(organization)
	}
	return openapi.GetMe200JSONResponse{Data: openapi.Me{
		Id: principal.UserID, Email: principal.Email, DisplayName: principal.Name, Organizations: organizations,
	}}, nil
}

// CreateOrganization implements openapi.StrictServerInterface.
func (h *Handler) CreateOrganization(ctx context.Context, r openapi.CreateOrganizationRequestObject) (openapi.CreateOrganizationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	created, err := h.service.Create(ctx, principal, r.Body.Name, r.Body.Slug)
	if err != nil {
		return nil, err
	}
	return openapi.CreateOrganization201JSONResponse{Data: toOrganization(created)}, nil
}

// ListPermissions implements openapi.StrictServerInterface.
func (h *Handler) ListPermissions(ctx context.Context, r openapi.ListPermissionsRequestObject) (openapi.ListPermissionsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	permissions := []openapi.Permission{}
	err = h.service.guard.DoAsMember(ctx, principal.Scope(r.Params.XOrganizationId), func(_ context.Context, _ pgx.Tx, actor authorization.Actor) error {
		grants := actor.Grants()
		permissions = make([]openapi.Permission, len(grants))
		for i, grant := range grants {
			permissions[i] = openapi.Permission{Key: string(grant.Permission), Scope: openapi.PermissionScope(grant.Reach)}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return openapi.ListPermissions200JSONResponse{Data: permissions}, nil
}

// ListRoles implements openapi.StrictServerInterface.
func (h *Handler) ListRoles(ctx context.Context, r openapi.ListRolesRequestObject) (openapi.ListRolesResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	scope := principal.Scope(r.Params.XOrganizationId)
	roles := []openapi.Role{}
	err = h.service.guard.Do(ctx, scope, authorization.MemberManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		rows, err := authorization.ListRoles(ctx, tx, scope.OrganizationID)
		roles = make([]openapi.Role, len(rows))
		for i, row := range rows {
			roles[i] = openapi.Role{Id: row.ID, Key: openapi.RoleKey(row.Key)}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return openapi.ListRoles200JSONResponse{Data: roles}, nil
}

// ListMembers implements openapi.StrictServerInterface.
func (h *Handler) ListMembers(ctx context.Context, r openapi.ListMembersRequestObject) (openapi.ListMembersResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	members, next, err := h.service.ListMembers(ctx, principal.Scope(r.Params.XOrganizationId), page)
	if err != nil {
		return nil, err
	}
	data := make([]openapi.Member, len(members))
	for i, member := range members {
		data[i] = toMember(member)
	}
	return openapi.ListMembers200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// SetMemberRoles implements openapi.StrictServerInterface.
func (h *Handler) SetMemberRoles(ctx context.Context, r openapi.SetMemberRolesRequestObject) (openapi.SetMemberRolesResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	member, err := h.service.SetRoles(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, fromRoleKeys(r.Body.Roles))
	if err != nil {
		return nil, err
	}
	return openapi.SetMemberRoles200JSONResponse{Data: toMember(member)}, nil
}

// RevokeMember implements openapi.StrictServerInterface.
func (h *Handler) RevokeMember(ctx context.Context, r openapi.RevokeMemberRequestObject) (openapi.RevokeMemberResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	member, err := h.service.Revoke(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.RevokeMember200JSONResponse{Data: toMember(member)}, nil
}

// CreateInvitation implements openapi.StrictServerInterface.
func (h *Handler) CreateInvitation(ctx context.Context, r openapi.CreateInvitationRequestObject) (openapi.CreateInvitationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	created, err := h.service.Invite(ctx, principal.Scope(r.Params.XOrganizationId), string(r.Body.Email), fromRoleKeys(r.Body.Roles))
	if err != nil {
		return nil, err
	}
	return openapi.CreateInvitation201JSONResponse{Data: toInvitation(created)}, nil
}

// ListInvitations implements openapi.StrictServerInterface.
func (h *Handler) ListInvitations(ctx context.Context, r openapi.ListInvitationsRequestObject) (openapi.ListInvitationsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	invitations, next, err := h.service.ListInvitations(ctx, principal.Scope(r.Params.XOrganizationId), page)
	if err != nil {
		return nil, err
	}
	data := make([]openapi.Invitation, len(invitations))
	for i, invitation := range invitations {
		data[i] = toInvitation(invitation)
	}
	return openapi.ListInvitations200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// RevokeInvitation implements openapi.StrictServerInterface.
func (h *Handler) RevokeInvitation(ctx context.Context, r openapi.RevokeInvitationRequestObject) (openapi.RevokeInvitationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	revoked, err := h.service.RevokeInvitation(ctx, principal.Scope(r.Params.XOrganizationId), r.Id)
	if err != nil {
		return nil, err
	}
	return openapi.RevokeInvitation200JSONResponse{Data: toInvitation(revoked)}, nil
}

// AcceptInvitation implements openapi.StrictServerInterface.
func (h *Handler) AcceptInvitation(ctx context.Context, r openapi.AcceptInvitationRequestObject) (openapi.AcceptInvitationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	joined, err := h.service.Accept(ctx, principal, r.Body.Token)
	if err != nil {
		return nil, err
	}
	return openapi.AcceptInvitation200JSONResponse{Data: toOrganization(joined)}, nil
}

func toOrganization(o Organization) openapi.Organization {
	return openapi.Organization{Id: o.ID, Name: o.Name, Slug: o.Slug}
}

func toInvitation(i store.ListInvitationsRow) openapi.Invitation {
	roles := make([]openapi.RoleKey, len(i.RoleKeys))
	for n, key := range i.RoleKeys {
		roles[n] = openapi.RoleKey(key)
	}
	return openapi.Invitation{
		Id: i.ID, Email: i.Email, Roles: roles, CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt,
		InvitedBy: openapi.UserRef{Id: i.InvitedBy, DisplayName: i.InviterName},
	}
}

func toMember(m Member) openapi.Member {
	return openapi.Member{
		Id: m.ID, Email: m.Email, Status: openapi.MemberStatus(m.Status), Roles: toRoleKeys(m.Roles),
		User: openapi.UserRef{Id: m.UserID, DisplayName: m.DisplayName},
	}
}

func toRoleKeys(roles []authorization.Role) []openapi.RoleKey {
	keys := make([]openapi.RoleKey, len(roles))
	for i, role := range roles {
		keys[i] = openapi.RoleKey(role)
	}
	return keys
}

func fromRoleKeys(keys []openapi.RoleKey) []authorization.Role {
	roles := make([]authorization.Role, len(keys))
	for i, key := range keys {
		roles[i] = authorization.Role(key)
	}
	return roles
}
