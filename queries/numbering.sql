-- name: NextNumber :one
-- The year follows the organization's own time zone.
INSERT INTO document_counters (organization_id, document_type, year, last_value)
SELECT o.id, @document_type, extract(year FROM now() AT TIME ZONE o.display_timezone)::smallint, 1
FROM organizations o WHERE o.id = @organization_id
ON CONFLICT (organization_id, document_type, year) DO UPDATE SET last_value = document_counters.last_value + 1
RETURNING year, last_value;
