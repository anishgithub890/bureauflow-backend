package operations

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"bureauflow/internal/operations/store"
	"bureauflow/internal/platform/database"
)

const maxLoggedDifferences = 100

// checks lists every check of app.reconciliation_differences, so that each reports a number
// even when nothing differs.
var checks = []string{
	"budget_ledger", "budget_reserved", "budget_committed", "budget_spent",
	"order_accepted", "order_invoiced", "receipt_allocated", "invoice_paid",
}

// Reconciler compares stored totals with the records behind them. It reports differences and
// never repairs them: a difference means a bug or a manual change, and somebody must find
// out which.
type Reconciler struct {
	db          *database.DB
	logger      *slog.Logger
	differences *prometheus.GaugeVec
}

// NewReconciler returns a Reconciler.
func NewReconciler(db *database.DB, logger *slog.Logger, registry prometheus.Registerer) *Reconciler {
	differences := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "bureauflow_reconciliation_differences", Help: "Stored totals that differ from the records behind them.",
	}, []string{"check"})
	registry.MustRegister(differences)
	return &Reconciler{db: db, logger: logger, differences: differences}
}

// Run checks all tenants and returns the number of differences.
func (r *Reconciler) Run(ctx context.Context) (int, error) {
	var found []store.DifferencesRow
	err := r.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		found, err = store.New(tx).Differences(ctx)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("reconcile totals: %w", err)
	}
	counts := map[string]int{}
	for i, d := range found {
		counts[d.CheckName]++
		if i < maxLoggedDifferences {
			r.logger.ErrorContext(ctx, "reconciliation: total differs", "check", d.CheckName, "organization_id", d.OrganizationID, "record_id", d.RecordID)
		}
	}
	for _, check := range checks {
		r.differences.WithLabelValues(check).Set(float64(counts[check]))
	}
	r.logger.InfoContext(ctx, "reconciliation finished", "differences", len(found))
	return len(found), nil
}
