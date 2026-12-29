package api_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/operations"
	"bureauflow/internal/platform/database"
	eventqueue "bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/telemetry"
	"bureauflow/tests/dbtest"
)

func metricsOf(registry *prometheus.Registry) string {
	w := httptest.NewRecorder()
	telemetry.Handler(registry).ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	return w.Body.String()
}

// reconcile returns the checks that differ for this company.
func (w worker) reconcile(organization string) (differences map[string]bool, logs, metrics string) {
	w.h.t.Helper()
	var out bytes.Buffer
	registry := prometheus.NewRegistry()
	_, err := operations.NewReconciler(w.db, slog.New(slog.NewTextHandler(&out, nil)), registry).Run(context.Background())
	require.NoError(w.h.t, err)
	differences = map[string]bool{}
	require.NoError(w.h.t, w.db.InAnonymousTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT check_name FROM app.reconciliation_differences() WHERE organization_id = $1", organization)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, name := range names {
			differences[name] = true
		}
		return err
	}))
	return differences, out.String(), metricsOf(registry)
}

// Each stored total is changed by hand; the matching check must notice it and no other.
func TestReconciliationFindsEveryKindOfDifference(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	w := h.works(9_000_000)
	w.settled()
	w.approved(5_000) // still reserved
	w.receive(w.issued(item{"3", 700, 500}), "2")
	differences, _, metrics := worker.reconcile(w.ID)
	require.Empty(t, differences)
	assert.Contains(t, metrics, `bureauflow_reconciliation_differences{check="invoice_paid"}`)

	for _, damage := range []struct {
		table, set, where string
		expected          []string
	}{
		{"budgets", "allocated_minor = allocated_minor + 1", "true", []string{"budget_ledger"}},
		{"budgets", "reserved_minor = reserved_minor + 1", "true", []string{"budget_ledger", "budget_reserved"}},
		{"budgets", "committed_minor = committed_minor + 1", "true", []string{"budget_ledger", "budget_committed"}},
		{"budgets", "spent_minor = spent_minor + 1", "true", []string{"budget_ledger", "budget_spent"}},
		{"requisitions", "reserved_minor = reserved_minor + 1", "state = 'APPROVED'", []string{"budget_reserved"}},
		{"purchase_order_lines", "accepted_qty = accepted_qty - 0.001", "accepted_qty = 2", []string{"order_accepted"}},
		{"purchase_order_lines", "invoiced_qty = invoiced_qty - 0.001", "invoiced_qty > 0", []string{"order_invoiced"}},
		{"purchase_order_lines", "committed_minor = committed_minor - 1", "committed_minor > 0", []string{"budget_committed"}},
		{"goods_receipt_lines", "allocated_qty = allocated_qty - 0.001", "allocated_qty > 0", []string{"receipt_allocated"}},
		{"payment_records", "amount_minor = amount_minor + 1", "state = 'RECORDED'", []string{"invoice_paid"}},
	} {
		h.rewrite(t, "CREATE TABLE IF NOT EXISTS saved_rows (t text, r jsonb)")
		h.rewrite(t, "INSERT INTO saved_rows SELECT '"+damage.table+"', to_jsonb(x) FROM "+damage.table+" x WHERE organization_id = $1", w.ID)
		h.rewrite(t, "UPDATE "+damage.table+" SET "+damage.set+" WHERE organization_id = $1 AND "+damage.where, w.ID)

		differences, logs, metrics := worker.reconcile(w.ID)

		names := make([]string, 0, len(differences))
		for name := range differences {
			names = append(names, name)
		}
		assert.ElementsMatch(t, damage.expected, names, damage.set)
		assert.Contains(t, logs, "organization_id="+w.ID)
		assert.NotContains(t, metrics, w.ID, "no tenants in metrics")
		column, _, _ := bytes.Cut([]byte(damage.set), []byte(" = "))
		h.rewrite(t, "UPDATE "+damage.table+" x SET "+string(column)+" = (s.r->>'"+string(column)+"')::numeric FROM saved_rows s WHERE s.r->>'id' = x.id::text AND x.organization_id = $1", w.ID)
		h.exec(t, "DROP TABLE saved_rows")
		restored, _, _ := worker.reconcile(w.ID)
		require.Empty(t, restored)
	}
}

func TestOnlyTheWorkerCanCallTheMonitoringFunctions(t *testing.T) {
	db, err := database.Open(context.Background(), dbtest.Start(t).App, 1)
	require.NoError(t, err)
	defer db.Close()
	for _, function := range []string{"reconciliation_differences", "files_waiting"} {
		err := db.InAnonymousTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, "SELECT * FROM app."+function+"()")
			return err
		})
		assert.Equal(t, "42501", database.SQLState(err), function)
	}
}

func TestQueuesAreMeasured(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	h.exec(t, "UPDATE outbox_events SET state = 'PROCESSED' WHERE state = 'DEAD'; UPDATE email_deliveries SET state = 'SKIPPED' WHERE state = 'DEAD'")
	h.exec(t, "DELETE FROM attachment_jobs; DELETE FROM attachments")
	o := h.office(10_000)
	worker.skipEvents()
	registry := prometheus.NewRegistry()
	registry.MustRegister(operations.NewBacklog(worker.db, slog.New(slog.DiscardHandler)))
	assert.Contains(t, metricsOf(registry), `bureauflow_queue_oldest_seconds{queue="files"} 0`)

	requisition, _ := o.submitted(100)
	o.uploaded(o.Engineer.person, "REQUISITION", requisition, "a.pdf", pdf)
	h.rewrite(t, "UPDATE attachments SET created_at = now() - interval '1 hour' WHERE organization_id = $1", o.ID)
	metrics := metricsOf(registry)
	assert.Regexp(t, `queue_waiting\{queue="events"\} [1-9]`, metrics)
	assert.Contains(t, metrics, `bureauflow_queue_waiting{queue="files"} 1`)
	assert.Regexp(t, `queue_oldest_seconds\{queue="files"\} 36\d\d`, metrics)

	h.exec(t, "UPDATE outbox_events SET state = 'DEAD' WHERE state = 'PENDING'")
	assert.Regexp(t, `queue_dead\{queue="events"\} [1-9]`, metricsOf(registry))
	h.exec(t, "UPDATE outbox_events SET state = 'PROCESSED' WHERE state = 'DEAD'")
}

func TestReplayingADeadEvent(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	o := h.office(10_000)
	worker.skipEvents()
	o.submitted(100)
	for range eventqueue.MaxAttempts {
		worker.processWith(func(context.Context, pgx.Tx, eventqueue.Delivery) error { return errors.New("broken") })
		h.exec(t, "UPDATE outbox_events SET available_at = now() WHERE state = 'PENDING'")
	}
	var id uuid.UUID
	require.NoError(t, h.admin.QueryRow(ctx, "SELECT id FROM outbox_events WHERE organization_id = $1 AND state = 'DEAD' LIMIT 1", o.ID).Scan(&id))

	require.Error(t, operations.Replay(ctx, worker.db, id, " "), "a reason is required")
	require.NoError(t, operations.Replay(ctx, worker.db, id, "mail template fixed"))
	require.ErrorIs(t, operations.Replay(ctx, worker.db, id, "again"), operations.ErrNotDead)
	require.ErrorIs(t, operations.Replay(ctx, worker.db, uuid.New(), "unknown"), operations.ErrNotDead)

	assert.Equal(t, 1, h.count("audit_logs", "organization_id = $1 AND action = 'event.replay' AND actor_id IS NULL AND after->>'reason' = 'mail template fixed'", o.ID))
	worker.process()
	assert.Equal(t, 1, h.count("outbox_events", "organization_id = $1 AND state = 'PROCESSED' AND id = '"+id.String()+"'", o.ID))
	h.exec(t, "UPDATE outbox_events SET state = 'PROCESSED' WHERE state = 'DEAD'")
}
