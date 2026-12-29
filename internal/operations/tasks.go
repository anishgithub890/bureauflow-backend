package operations

import (
	"context"

	"github.com/prometheus/client_golang/prometheus"
)

// Tasks counts the results of the worker's repeated tasks.
type Tasks struct {
	succeeded *prometheus.GaugeVec
	failed    *prometheus.CounterVec
}

// NewTasks returns a Tasks.
func NewTasks(registry prometheus.Registerer) *Tasks {
	tasks := &Tasks{
		succeeded: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "bureauflow_task_last_success_timestamp_seconds", Help: "When a task last succeeded.",
		}, []string{"task"}),
		failed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "bureauflow_task_failures_total", Help: "Failed runs of a task.",
		}, []string{"task"}),
	}
	registry.MustRegister(tasks.succeeded, tasks.failed)
	return tasks
}

// Track returns step with its results counted under name.
func (t *Tasks) Track(name string, step func(context.Context) error) func(context.Context) error {
	failed, succeeded := t.failed.WithLabelValues(name), t.succeeded.WithLabelValues(name)
	return func(ctx context.Context) error {
		err := step(ctx)
		switch {
		case err == nil:
			succeeded.SetToCurrentTime()
		case ctx.Err() == nil: // a shutdown is no failure
			failed.Inc()
		}
		return err
	}
}
