package operations_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"

	"bureauflow/internal/operations"
	"bureauflow/internal/platform/telemetry"
)

func TestTaskResultsAreCounted(t *testing.T) {
	registry := prometheus.NewRegistry()
	fail := errors.New("broken")
	outcome := fail
	step := operations.NewTasks(registry).Track("send emails", func(context.Context) error { return outcome })
	stopping, stop := context.WithCancel(context.Background())
	stop()

	assert.ErrorIs(t, step(context.Background()), fail)
	assert.ErrorIs(t, step(stopping), fail)
	metrics := func() string {
		w := httptest.NewRecorder()
		telemetry.Handler(registry).ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		return w.Body.String()
	}
	assert.Contains(t, metrics(), `bureauflow_task_failures_total{task="send emails"} 1`, "a shutdown is no failure")
	assert.Contains(t, metrics(), `bureauflow_task_last_success_timestamp_seconds{task="send emails"} 0`)

	outcome = nil
	assert.NoError(t, step(context.Background()))
	assert.NotContains(t, metrics(), `bureauflow_task_last_success_timestamp_seconds{task="send emails"} 0`)
}
