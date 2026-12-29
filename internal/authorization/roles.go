package authorization

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization/store"
)

// SeedRoles creates the fixed roles of a new organization.
func SeedRoles(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID) error {
	roles := store.InsertRolesParams{OrganizationID: organizationID}
	grants := store.InsertRolePermissionsParams{OrganizationID: organizationID}
	for role, permissions := range Catalogue() {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create role ID: %w", err)
		}
		roles.Ids, roles.Keys = append(roles.Ids, id), append(roles.Keys, string(role))
		for permission, reach := range permissions {
			grants.RoleIds = append(grants.RoleIds, id)
			grants.PermissionKeys = append(grants.PermissionKeys, string(permission))
			grants.Scopes = append(grants.Scopes, string(reach))
		}
	}
	queries := store.New(tx)
	if err := queries.InsertRoles(ctx, roles); err != nil {
		return fmt.Errorf("create roles: %w", err)
	}
	if err := queries.InsertRolePermissions(ctx, grants); err != nil {
		return fmt.Errorf("create role permissions: %w", err)
	}
	return nil
}

// SetRoles replaces the roles of a member. The caller checks who may do this.
func SetRoles(ctx context.Context, tx pgx.Tx, organizationID, membershipID, grantedBy uuid.UUID, roles []Role) error {
	if err := CheckCombination(roles); err != nil {
		return err
	}
	if err := ClearRoles(ctx, tx, organizationID, membershipID); err != nil {
		return err
	}
	inserted, err := store.New(tx).InsertMemberRoles(ctx, store.InsertMemberRolesParams{
		OrganizationID: organizationID, MembershipID: membershipID, GrantedBy: grantedBy, Keys: Keys(roles),
	})
	if err != nil {
		return fmt.Errorf("add roles: %w", err)
	}
	if inserted != int64(len(roles)) {
		return fmt.Errorf("add roles: expected %d, added %d", len(roles), inserted)
	}
	return nil
}

// ClearRoles removes every role of a member.
func ClearRoles(ctx context.Context, tx pgx.Tx, organizationID, membershipID uuid.UUID) error {
	err := store.New(tx).DeleteMemberRoles(ctx, store.DeleteMemberRolesParams{
		OrganizationID: organizationID, MembershipID: membershipID,
	})
	if err != nil {
		return fmt.Errorf("remove roles: %w", err)
	}
	return nil
}

// ListRoles returns the roles of an organization.
func ListRoles(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID) ([]store.ListRolesRow, error) {
	rows, err := store.New(tx).ListRoles(ctx, organizationID)
	if err != nil {
		return nil, fmt.Errorf("list roles: %w", err)
	}
	return rows, nil
}

// RolesOf returns the roles of several members.
func RolesOf(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, membershipIDs []uuid.UUID) (map[uuid.UUID][]Role, error) {
	rows, err := store.New(tx).RolesOfMembers(ctx, store.RolesOfMembersParams{
		OrganizationID: organizationID, MembershipIds: membershipIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("load roles: %w", err)
	}
	roles := make(map[uuid.UUID][]Role, len(membershipIDs))
	for _, row := range rows {
		roles[row.MembershipID] = append(roles[row.MembershipID], Role(row.Key))
	}
	return roles, nil
}

// Keys returns the role names as plain strings.
func Keys(roles []Role) []string {
	keys := make([]string, len(roles))
	for i, role := range roles {
		keys[i] = string(role)
	}
	return keys
}
