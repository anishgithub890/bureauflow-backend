-- name: InsertProject :exec
INSERT INTO projects (id, organization_id, code, name) VALUES (@id, @organization_id, @code, @name);

-- name: ListProjects :many
-- assigned_to limits the result to one member's projects; NULL returns all.
SELECT p.id, p.code, p.name, p.status, p.version, p.created_at FROM projects p
WHERE p.organization_id = @organization_id
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = p.organization_id
      AND pm.project_id = p.id AND pm.membership_id = sqlc.narg(assigned_to)))
  AND (sqlc.narg(id)::uuid IS NULL OR p.id = sqlc.narg(id))
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (p.created_at, p.id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY p.created_at DESC, p.id DESC LIMIT @row_limit;

-- name: ProjectVisible :one
SELECT EXISTS (
  SELECT 1 FROM projects p WHERE p.organization_id = @organization_id AND p.id = @id
    AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM project_members pm WHERE pm.organization_id = p.organization_id
        AND pm.project_id = p.id AND pm.membership_id = sqlc.narg(assigned_to))));

-- name: LockProject :one
SELECT id, code, name, status, version, created_at FROM projects
WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: UpdateProject :exec
UPDATE projects SET name = @name, status = @status, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: ProjectMembers :many
SELECT pm.membership_id AS id, u.display_name FROM project_members pm
JOIN memberships m ON m.organization_id = pm.organization_id AND m.id = pm.membership_id
JOIN users u ON u.id = m.user_id
WHERE pm.organization_id = @organization_id AND pm.project_id = @project_id ORDER BY u.display_name, pm.membership_id;

-- name: DeleteProjectMembers :exec
DELETE FROM project_members WHERE organization_id = @organization_id AND project_id = @project_id;

-- name: InsertProjectMembers :exec
INSERT INTO project_members (organization_id, project_id, membership_id)
SELECT @organization_id::uuid, @project_id::uuid, unnest(@membership_ids::uuid[]);

-- name: DeleteMemberAssignments :exec
DELETE FROM project_members WHERE organization_id = @organization_id AND membership_id = @membership_id;

-- name: InsertSite :exec
INSERT INTO sites (id, organization_id, project_id, name, address)
VALUES (@id, @organization_id, @project_id, @name, @address);

-- name: ListSites :many
SELECT id, project_id, name, address, is_active FROM sites
WHERE organization_id = @organization_id AND project_id = @project_id ORDER BY name, id;

-- name: LockSite :one
SELECT id, project_id, name, address, is_active FROM sites
WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: UpdateSite :exec
UPDATE sites SET name = @name, address = @address, is_active = @is_active, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: InsertCostCategory :exec
INSERT INTO cost_categories (id, organization_id, name) VALUES (@id, @organization_id, @name);

-- name: ListCostCategories :many
SELECT id, name, is_active FROM cost_categories WHERE organization_id = @organization_id ORDER BY name, id;

-- name: LockCostCategory :one
SELECT id, name, is_active FROM cost_categories
WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: UpdateCostCategory :exec
UPDATE cost_categories SET name = @name, is_active = @is_active WHERE organization_id = @organization_id AND id = @id;

-- name: ProjectStatus :one
-- assigned_to requires that member to be assigned; NULL accepts any project.
SELECT p.status FROM projects p
WHERE p.organization_id = @organization_id AND p.id = @id
  AND (sqlc.narg(assigned_to)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project_members pm WHERE pm.organization_id = p.organization_id
      AND pm.project_id = p.id AND pm.membership_id = sqlc.narg(assigned_to)));

-- name: CategoryIsActive :one
SELECT EXISTS (SELECT 1 FROM cost_categories WHERE organization_id = @organization_id AND id = @id AND is_active);

-- name: SiteIsUsable :one
SELECT EXISTS (SELECT 1 FROM sites
  WHERE organization_id = @organization_id AND project_id = @project_id AND id = @id AND is_active);
