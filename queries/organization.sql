-- name: InsertOrganization :exec
INSERT INTO organizations (id, name, slug) VALUES (@id, @name, @slug);

-- name: GetOrganization :one
SELECT id, name, slug FROM organizations WHERE id = @id;

-- name: LockOrganization :one
SELECT id FROM organizations WHERE id = @id FOR NO KEY UPDATE;

-- name: GetDetails :one
SELECT id, name, slug, legal_name, address, tax_number, version FROM organizations WHERE id = @id;

-- name: UpdateDetails :exec
UPDATE organizations SET legal_name = @legal_name, address = @address, tax_number = @tax_number,
  version = version + 1, updated_at = now() WHERE id = @id;

-- name: MyOrganizations :many
-- Runs without a tenant; the own_* policies limit it to the current user.
SELECT o.id, o.name, o.slug
FROM memberships m JOIN organizations o ON o.id = m.organization_id
WHERE m.user_id = @user_id AND m.status = 'ACTIVE' AND o.status = 'ACTIVE'
ORDER BY o.name, o.id;

-- name: ActiveMembership :one
SELECT m.id
FROM memberships m JOIN organizations o ON o.id = m.organization_id
WHERE m.organization_id = @organization_id AND m.user_id = @user_id
  AND m.status = 'ACTIVE' AND o.status = 'ACTIVE';

-- name: CountActiveMembers :one
SELECT count(*) FROM memberships
WHERE organization_id = @organization_id AND status = 'ACTIVE' AND id = ANY(@ids::uuid[]);

-- name: InsertMembership :exec
INSERT INTO memberships (id, organization_id, user_id) VALUES (@id, @organization_id, @user_id);

-- name: MembershipByID :one
SELECT m.id, m.user_id, m.status, m.created_at, u.email, u.display_name
FROM memberships m JOIN users u ON u.id = m.user_id
WHERE m.organization_id = @organization_id AND m.id = @id;

-- name: MembershipByUser :one
SELECT id, status FROM memberships WHERE organization_id = @organization_id AND user_id = @user_id;

-- name: SetMembershipStatus :exec
UPDATE memberships SET status = @status, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: ListMemberships :many
SELECT m.id, m.user_id, m.status, m.created_at, u.email, u.display_name
FROM memberships m JOIN users u ON u.id = m.user_id
WHERE m.organization_id = @organization_id
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (m.created_at, m.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY m.created_at DESC, m.id DESC LIMIT @row_limit;

-- name: ActiveMemberWithEmailExists :one
SELECT EXISTS (
  SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
  WHERE m.organization_id = @organization_id AND m.status = 'ACTIVE' AND u.email = @email);

-- name: RevokeOpenInvitations :exec
UPDATE invitations SET revoked_at = now()
WHERE organization_id = @organization_id AND email = @email AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: ListInvitations :many
-- Neither accepted nor revoked; expired ones are included.
SELECT i.id, i.email, i.expires_at, i.created_at, i.invited_by, u.display_name AS inviter_name,
  ARRAY(SELECT r.key FROM invitation_roles ir
        JOIN roles r ON r.organization_id = ir.organization_id AND r.id = ir.role_id
        WHERE ir.organization_id = i.organization_id AND ir.invitation_id = i.id ORDER BY r.key)::text[] AS role_keys
FROM invitations i JOIN users u ON u.id = i.invited_by
WHERE i.organization_id = @organization_id AND i.accepted_at IS NULL AND i.revoked_at IS NULL
  AND (sqlc.narg(id)::uuid IS NULL OR i.id = sqlc.narg(id))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (i.created_at, i.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY i.created_at DESC, i.id DESC LIMIT @row_limit;

-- name: InvitationExists :one
SELECT EXISTS (SELECT 1 FROM invitations WHERE organization_id = @organization_id AND id = @id);

-- name: RevokeInvitation :exec
UPDATE invitations SET revoked_at = now()
WHERE organization_id = @organization_id AND id = @id AND accepted_at IS NULL AND revoked_at IS NULL;

-- name: InsertInvitation :exec
INSERT INTO invitations (id, organization_id, email, token_hash, expires_at, invited_by)
VALUES (@id, @organization_id, @email, @token_hash, @expires_at, @invited_by);

-- name: InsertInvitationRoles :execrows
INSERT INTO invitation_roles (organization_id, invitation_id, role_id)
SELECT r.organization_id, @invitation_id::uuid, r.id FROM roles r
WHERE r.organization_id = @organization_id AND r.key = ANY(@keys::text[]);

-- name: InvitationOrganization :one
-- The nil UUID means the token is unknown.
SELECT COALESCE(app.invitation_org(@token_hash::bytea), '00000000-0000-0000-0000-000000000000')::uuid AS organization_id;

-- name: LockOpenInvitation :one
SELECT id, email, invited_by FROM invitations
WHERE organization_id = @organization_id AND token_hash = @token_hash
  AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()
FOR NO KEY UPDATE;

-- name: InvitationRoleKeys :many
SELECT r.key FROM invitation_roles ir
JOIN roles r ON r.organization_id = ir.organization_id AND r.id = ir.role_id
WHERE ir.organization_id = @organization_id AND ir.invitation_id = @invitation_id ORDER BY r.key;

-- name: AcceptInvitation :exec
UPDATE invitations SET accepted_at = now() WHERE organization_id = @organization_id AND id = @id;
