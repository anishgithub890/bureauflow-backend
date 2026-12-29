-- name: InsertRoles :exec
INSERT INTO roles (id, organization_id, key)
SELECT unnest(@ids::uuid[]), @organization_id::uuid, unnest(@keys::text[]);

-- name: InsertRolePermissions :exec
INSERT INTO role_permissions (organization_id, role_id, permission_key, scope)
SELECT @organization_id::uuid, unnest(@role_ids::uuid[]), unnest(@permission_keys::text[]), unnest(@scopes::text[]);

-- name: ListRoles :many
SELECT id, key FROM roles WHERE organization_id = @organization_id ORDER BY key;

-- name: GrantsOf :many
SELECT rp.permission_key, rp.scope
FROM member_roles mr
JOIN role_permissions rp ON rp.organization_id = mr.organization_id AND rp.role_id = mr.role_id
WHERE mr.organization_id = @organization_id AND mr.membership_id = @membership_id;

-- name: RolesOfMembers :many
SELECT mr.membership_id, r.key
FROM member_roles mr
JOIN roles r ON r.organization_id = mr.organization_id AND r.id = mr.role_id
WHERE mr.organization_id = @organization_id AND mr.membership_id = ANY(@membership_ids::uuid[])
ORDER BY r.key;

-- name: DeleteMemberRoles :exec
DELETE FROM member_roles WHERE organization_id = @organization_id AND membership_id = @membership_id;

-- name: InsertMemberRoles :execrows
INSERT INTO member_roles (organization_id, membership_id, role_id, granted_by)
SELECT r.organization_id, @membership_id::uuid, r.id, @granted_by::uuid
FROM roles r WHERE r.organization_id = @organization_id AND r.key = ANY(@keys::text[]);
