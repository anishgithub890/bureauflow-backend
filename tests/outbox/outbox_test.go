// Package outbox_test checks that events survive crashes and are finished once (FR16).
package outbox_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/outbox"
	"bureauflow/tests/dbtest"
)

type fixture struct {
	t            *testing.T
	admin        *pgxpool.Pool
	worker       *database.DB
	organization uuid.UUID
}

func setup(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	urls := dbtest.Start(t)
	admin, err := pgxpool.New(ctx, urls.Admin)
	require.NoError(t, err)
	t.Cleanup(admin.Close)
	worker, err := database.Open(ctx, urls.Worker, 6)
	require.NoError(t, err)
	t.Cleanup(worker.Close)
	f := fixture{t: t, admin: admin, worker: worker, organization: uuid.New()}
	f.exec("TRUNCATE outbox_events")
	f.exec("INSERT INTO organizations (id, name, slug) VALUES ($1, 'Test', $2)", f.organization, "t-"+uuid.NewString()[:8])
	return f
}

func (f fixture) exec(sql string, args ...any) {
	f.t.Helper()
	_, err := f.admin.Exec(context.Background(), sql, args...)
	require.NoError(f.t, err)
}

func (f fixture) append(count int) {
	f.t.Helper()
	for range count {
		f.exec(`INSERT INTO outbox_events (id, organization_id, event_type, aggregate_id, payload, correlation_id)
			VALUES ($1, $2, 'test.happened', $1, '{}', 'trace')`, uuid.New(), f.organization)
	}
}

type row struct {
	State     string
	Attempts  int
	LastError *string
	Delay     float64
}

func (f fixture) only() (r row) {
	f.t.Helper()
	require.NoError(f.t, f.admin.QueryRow(context.Background(),
		"SELECT state, attempts, last_error, extract(epoch FROM available_at - now())::float8 FROM outbox_events").
		Scan(&r.State, &r.Attempts, &r.LastError, &r.Delay))
	return r
}

func (f fixture) count(sql string, args ...any) (n int) {
	f.t.Helper()
	require.NoError(f.t, f.admin.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

func (f fixture) new(handle outbox.Handler, lease time.Duration) *outbox.Worker {
	return outbox.NewWorker(f.worker, slog.New(slog.DiscardHandler), handle, 5*time.Millisecond, lease)
}

// leaveTrace writes to the tenant's audit log, so repeated effects would be visible.
func leaveTrace(ctx context.Context, tx pgx.Tx, event outbox.Delivery) error {
	_, err := tx.Exec(ctx, `INSERT INTO audit_logs (id, organization_id, action, entity_type, entity_id, correlation_id)
		VALUES ($1, $2, 'handled', 'test', $3, $4)`, uuid.New(), event.OrganizationID, event.ID, event.CorrelationID)
	return err
}

func TestWorkersShareEventsWithoutRepeating(t *testing.T) {
	f := setup(t)
	f.append(200)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { f.new(leaveTrace, time.Minute).Run(ctx) })
	}

	done := func() bool { return f.count("SELECT count(*) FROM outbox_events WHERE state <> 'PROCESSED'") == 0 }
	assert.Eventually(t, done, 20*time.Second, 20*time.Millisecond)
	cancel()
	wg.Wait()

	assert.Equal(t, 200, f.count("SELECT count(*) FROM audit_logs WHERE organization_id = $1", f.organization))
	assert.Equal(t, 200, f.count("SELECT count(DISTINCT entity_id) FROM audit_logs WHERE organization_id = $1", f.organization))
}

func TestFailedEventIsRetriedLater(t *testing.T) {
	f := setup(t)
	f.append(1)
	failing := f.new(func(ctx context.Context, tx pgx.Tx, event outbox.Delivery) error {
		require.NoError(t, leaveTrace(ctx, tx, event))
		return errors.New("boom " + strings.Repeat("é", 1000))
	}, time.Minute)

	found, err := failing.ProcessNext(context.Background())

	require.NoError(t, err)
	assert.True(t, found)
	r := f.only()
	assert.Equal(t, "PENDING", r.State)
	assert.Equal(t, 1, r.Attempts)
	assert.Positive(t, r.Delay)
	assert.LessOrEqual(t, r.Delay, 4.0)
	assert.Len(t, []rune(*r.LastError), 500)
	assert.Zero(t, f.count("SELECT count(*) FROM audit_logs WHERE organization_id = $1", f.organization), "its effects were undone")
	found, err = failing.ProcessNext(context.Background())
	require.NoError(t, err)
	assert.False(t, found, "not due yet")
	f.exec("UPDATE outbox_events SET available_at = now()")
	_, err = f.new(leaveTrace, time.Minute).ProcessNext(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "PROCESSED", f.only().State)
}

func TestEventIsGivenUpAfterTenAttempts(t *testing.T) {
	for name, attempts := range map[string]int{"last failure": 9, "crashed every time": 10} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.append(1)
			f.exec("UPDATE outbox_events SET attempts = $1", attempts)
			called := false

			_, err := f.new(func(context.Context, pgx.Tx, outbox.Delivery) error {
				called = true
				return errors.New("boom")
			}, time.Minute).ProcessNext(context.Background())

			require.NoError(t, err)
			assert.Equal(t, "DEAD", f.only().State)
			assert.Equal(t, attempts == 9, called, "an event that keeps crashing the worker is not run again")
		})
	}
}

// A worker that stalls past its lease must not finish an event that another one took over.
func TestSlowWorkerLosesItsLease(t *testing.T) {
	f := setup(t)
	f.append(1)
	slow := f.new(func(ctx context.Context, tx pgx.Tx, event outbox.Delivery) error {
		f.exec("UPDATE outbox_events SET available_at = now()") // the lease ends
		found, err := f.new(leaveTrace, time.Minute).ProcessNext(ctx)
		require.NoError(t, err)
		require.True(t, found, "another worker takes over")
		return leaveTrace(ctx, tx, event)
	}, time.Minute)

	_, err := slow.ProcessNext(context.Background())

	assert.ErrorContains(t, err, "lease ended")
	assert.Equal(t, "PROCESSED", f.only().State)
	assert.Equal(t, 1, f.count("SELECT count(*) FROM audit_logs WHERE organization_id = $1", f.organization))
}

// If the process dies, nothing reports back. The event returns when the lease ends.
func TestEventReturnsAfterACrash(t *testing.T) {
	f := setup(t)
	f.append(1)
	ctx, crash := context.WithCancel(context.Background())
	_, err := f.new(func(context.Context, pgx.Tx, outbox.Delivery) error {
		crash()
		return ctx.Err()
	}, 300*time.Millisecond).ProcessNext(ctx)
	require.Error(t, err)
	assert.Equal(t, "PENDING", f.only().State)

	next := f.new(leaveTrace, time.Minute)
	recovered := func() bool {
		found, err := next.ProcessNext(context.Background())
		return err == nil && found
	}
	assert.False(t, recovered(), "still leased")
	assert.Eventually(t, recovered, 5*time.Second, 50*time.Millisecond)
	assert.Equal(t, "PROCESSED", f.only().State)
}

func TestCleanupRemovesOnlyOldRecords(t *testing.T) {
	f := setup(t)
	f.append(3)
	f.exec(`WITH numbered AS (SELECT id, row_number() OVER () AS n FROM outbox_events)
		UPDATE outbox_events e SET state = CASE WHEN n = 3 THEN 'DEAD' ELSE 'PROCESSED' END,
			processed_at = now() - CASE WHEN n = 2 THEN interval '1 day' ELSE interval '31 days' END
		FROM numbered WHERE numbered.id = e.id`)
	user := uuid.New()
	f.exec("INSERT INTO users (id, issuer, subject, email, display_name) VALUES ($1, 'x', $2, 'x@example.test', 'X')", user, user.String())
	f.exec("DELETE FROM idempotency_keys")
	for key, age := range map[string]string{"old-key-1": "8 days", "new-key-1": "6 days"} {
		f.exec(`INSERT INTO idempotency_keys (organization_id, actor_id, operation, key, request_hash, created_at)
			VALUES ($1, $2, 'x', $3, sha256('x'), now() - $4::text::interval)`, f.organization, user, key, age)
	}

	require.NoError(t, f.new(leaveTrace, time.Minute).Cleanup(context.Background()))

	assert.Equal(t, 2, f.count("SELECT count(*) FROM outbox_events"), "recent and failed events stay")
	assert.Equal(t, 1, f.count("SELECT count(*) FROM idempotency_keys WHERE key = 'new-key-1'"))
	assert.Equal(t, 1, f.count("SELECT count(*) FROM idempotency_keys"))
}
