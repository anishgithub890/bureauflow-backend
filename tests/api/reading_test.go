package api_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/workflow"
	"bureauflow/tests/dbtest"
)

// Row-level security keeps PostgreSQL from using an index for some harmless expressions, such
// as COALESCE. Then it reads the documents of all companies to find one. Only the API's own
// role shows this, so the test counts what that role reads.
func TestLookupsDoNotReadEveryDocument(t *testing.T) {
	const others = 5_000
	ctx := context.Background()
	h := newHarness(t)
	o := h.office(1_000_000)
	id, _ := o.submitted(1_000)
	_, err := h.admin.Exec(ctx, `INSERT INTO requisitions (id, organization_id, project_id, cost_category_id, requester_id, state, required_date, justification)
		SELECT uuidv7(), organization_id, project_id, cost_category_id, requester_id, 'CANCELLED', required_date, 'old'
		FROM requisitions, generate_series(1, $2::int) WHERE id = $1`, id, others)
	require.NoError(t, err)
	h.exec(t, "ANALYZE requisitions, workflow_instances, approval_tasks, approval_task_candidates")
	var scope database.Scope
	require.NoError(t, h.admin.QueryRow(ctx, "SELECT organization_id, requester_id FROM requisitions WHERE id = $1", id).
		Scan(&scope.OrganizationID, &scope.UserID))
	db, err := database.Open(ctx, dbtest.Start(t).App, 1)
	require.NoError(t, err)
	t.Cleanup(db.Close)

	for name, read := range map[string]func(context.Context, pgx.Tx) error{
		"approvals of one request": func(ctx context.Context, tx pgx.Tx) error {
			tasks, err := workflow.Engine{}.History(ctx, tx, scope.OrganizationID, openapi.SubjectTypeREQUISITION, uuid.MustParse(id))
			assert.Len(t, tasks, 1)
			return err
		},
		"late approvals": func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT * FROM overdue_items WHERE rule = 'APPROVAL'")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			var rows int
			require.NoError(t, db.InTenantTx(ctx, scope, func(ctx context.Context, tx pgx.Tx) error {
				if err := read(ctx, tx); err != nil {
					return err
				}
				return tx.QueryRow(ctx, `SELECT seq_tup_read + idx_tup_fetch FROM pg_stat_xact_user_tables WHERE relname = 'requisitions'`).Scan(&rows)
			}))
			assert.Less(t, rows, others/10, "requisitions read")
		})
	}
}
