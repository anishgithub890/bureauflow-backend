-- name: InsertSupplier :exec
INSERT INTO suppliers (id, organization_id, code, name, contact_name, email, phone, address, tax_number, payment_terms)
VALUES (@id, @organization_id, @code, @name, @contact_name, @email, @phone, @address, @tax_number, @payment_terms);

-- name: ListSuppliers :many
SELECT id, code, name, contact_name, email, phone, address, tax_number, payment_terms, is_active, version, created_at
FROM suppliers
WHERE organization_id = @organization_id
  AND (sqlc.narg(id)::uuid IS NULL OR id = sqlc.narg(id))
  AND (sqlc.narg(is_active)::boolean IS NULL OR is_active = sqlc.narg(is_active))
  AND (sqlc.narg(search)::text IS NULL OR strpos(name_key, lower(sqlc.narg(search))) > 0
    OR strpos(lower(code), lower(sqlc.narg(search))) > 0)
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC LIMIT @row_limit;

-- name: LockSupplier :one
SELECT id, code, name, contact_name, email, phone, address, tax_number, payment_terms, is_active, version, created_at
FROM suppliers WHERE organization_id = @organization_id AND id = @id FOR NO KEY UPDATE;

-- name: UpdateSupplier :exec
UPDATE suppliers SET name = @name, contact_name = @contact_name, email = @email, phone = @phone, address = @address,
  tax_number = @tax_number, payment_terms = @payment_terms, is_active = @is_active, version = version + 1, updated_at = now()
WHERE organization_id = @organization_id AND id = @id;

-- name: SupplierIsActive :one
SELECT is_active FROM suppliers WHERE organization_id = @organization_id AND id = @id;
