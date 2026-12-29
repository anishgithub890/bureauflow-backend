// Package migrations_test checks that migrations also work on a database that is in use.
package migrations_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/tests/dbtest"
)

// Migration 3 must give existing organizations their approval policies, and must leave
// row-level security forced afterwards.
func TestExistingOrganizationsGetDefaultPolicies(t *testing.T) {
	ctx := context.Background()
	urls := dbtest.Start(t)
	db, err := sql.Open("pgx", urls.Owner)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("../../migrations"))
	require.NoError(t, err)
	admin, err := pgx.Connect(ctx, urls.Admin)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close(ctx)) })

	_, err = provider.DownTo(ctx, 2)
	require.NoError(t, err)
	for _, slug := range []string{"first", "second"} {
		id := uuid.New()
		_, err = admin.Exec(ctx, "INSERT INTO organizations (id, name, slug) VALUES ($1, $2, $2)", id, slug)
		require.NoError(t, err)
		_, err = admin.Exec(ctx, `INSERT INTO roles (id, organization_id, key)
			SELECT uuidv7(), $1, unnest(ARRAY['project_manager', 'finance_approver', 'requester'])`, id)
		require.NoError(t, err)
	}
	_, err = provider.Up(ctx)
	require.NoError(t, err)

	rows, err := admin.Query(ctx, `SELECT o.slug || ' ' || w.subject_type || ' ' || r.key
		FROM organizations o
		JOIN workflows w ON w.organization_id = o.id
		JOIN workflow_versions v ON v.workflow_id = w.id AND v.published_at IS NOT NULL
		JOIN workflow_steps s ON s.workflow_version_id = v.id
		JOIN roles r ON r.id = s.role_id AND r.organization_id = o.id ORDER BY 1`)
	require.NoError(t, err)
	policies, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{
		"first PURCHASE_ORDER finance_approver", "first REQUISITION project_manager",
		"second PURCHASE_ORDER finance_approver", "second REQUISITION project_manager",
	}, policies)
	rows, err = admin.Query(ctx, `SELECT r.key || ' ' || p.permission_key || ' ' || p.scope FROM role_permissions p
		JOIN roles r ON r.id = p.role_id JOIN organizations o ON o.id = r.organization_id WHERE o.slug = 'first' ORDER BY 1`)
	require.NoError(t, err)
	granted, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{
		"finance_approver quotation.read ORG", "finance_approver supplier.read ORG", "project_manager quotation.read PROJECT",
	}, granted, "existing organizations get the new read permissions")
	var unforced int
	require.NoError(t, admin.QueryRow(ctx, `SELECT count(*) FROM pg_class
		WHERE relname IN ('organizations', 'roles') AND relkind = 'r' AND NOT relforcerowsecurity`).Scan(&unforced))
	assert.Zero(t, unforced)
}
