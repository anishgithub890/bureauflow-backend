-- name: IsFuture :one
-- Days follow the organization's own time zone.
SELECT (@day::date > (now() AT TIME ZONE display_timezone)::date)::boolean FROM organizations WHERE id = @organization_id;
