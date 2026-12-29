// Package operations tells the people who run BureauFlow what needs their attention. It
// reads across modules and tenants, but returns no names or amounts.
package operations

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"bureauflow/internal/operations/store"
	"bureauflow/internal/platform/database"
)

const backlogTimeout = 5 * time.Second

var (
	waitingDesc = prometheus.NewDesc("bureauflow_queue_waiting", "Items waiting for the worker.", []string{"queue"}, nil)
	oldestDesc  = prometheus.NewDesc("bureauflow_queue_oldest_seconds", "Age of the oldest waiting item.", []string{"queue"}, nil)
	deadDesc    = prometheus.NewDesc("bureauflow_queue_dead", "Items given up after too many attempts.", []string{"queue"}, nil)
)

// Backlog measures the worker's queues each time Prometheus asks, so the numbers are right
// even if the worker is stuck.
type Backlog struct {
	db     *database.DB
	logger *slog.Logger
}

// NewBacklog returns a Backlog.
func NewBacklog(db *database.DB, logger *slog.Logger) *Backlog {
	return &Backlog{db: db, logger: logger}
}

// Describe implements prometheus.Collector.
func (b *Backlog) Describe(ch chan<- *prometheus.Desc) {
	ch <- waitingDesc
	ch <- oldestDesc
	ch <- deadDesc
}

// Collect implements prometheus.Collector. If the database does not answer, the numbers
// are missing and the alert for missing numbers fires.
func (b *Backlog) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), backlogTimeout)
	defer cancel()
	var row store.BacklogRow
	err := b.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		row, err = store.New(tx).Backlog(ctx)
		return err
	})
	if err != nil {
		b.logger.ErrorContext(ctx, "measure queues", "error", err)
		return
	}
	gauge := func(desc *prometheus.Desc, value float64, queue string) {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, queue)
	}
	gauge(waitingDesc, float64(row.EventsWaiting), "events")
	gauge(oldestDesc, row.EventsOldest, "events")
	gauge(deadDesc, float64(row.EventsDead), "events")
	gauge(waitingDesc, float64(row.EmailsWaiting), "emails")
	gauge(oldestDesc, row.EmailsOldest, "emails")
	gauge(deadDesc, float64(row.EmailsDead), "emails")
	gauge(waitingDesc, float64(row.FilesWaiting), "files")
	gauge(oldestDesc, row.FilesOldest, "files")
}
