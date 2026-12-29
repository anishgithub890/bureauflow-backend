package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/database"
	"bureauflow/migrations"
	"bureauflow/tests/dbtest"
)

// open also returns the pool, so tests can look at a connection without a tenant.
func open(t *testing.T, url string, maxConns int32) (*database.DB, *pgxpool.Pool) {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(url)
	require.NoError(t, err)
	cfg.MaxConns = maxConns
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return database.New(pool), pool
}

func newScope() database.Scope {
	return database.Scope{OrganizationID: uuid.New(), UserID: uuid.New()}
}

func readContext(ctx context.Context, tx pgx.Tx) (org, user *uuid.UUID, err error) {
	err = tx.QueryRow(ctx, "SELECT app.current_org_id(), app.current_user_id()").Scan(&org, &user)
	return org, user, err
}

func TestMigrationsAreRepeatable(t *testing.T) {
	urls := dbtest.Start(t)

	version, err := migrations.Up(context.Background(), urls.Owner)

	require.NoError(t, err)
	assert.Positive(t, version)
}

func TestTenantTxSetsContext(t *testing.T) {
	db, _ := open(t, dbtest.Start(t).App, 2)
	scope := newScope()

	err := db.InTenantTx(context.Background(), scope, func(ctx context.Context, tx pgx.Tx) error {
		org, user, err := readContext(ctx, tx)
		require.NoError(t, err)
		assert.Equal(t, &scope.OrganizationID, org)
		assert.Equal(t, &scope.UserID, user)
		return nil
	})

	assert.NoError(t, err)
}

// N02: with a single pooled connection, nothing of one tenant's context survives.
func TestTenantContextDoesNotLeakThroughThePool(t *testing.T) {
	ctx := context.Background()
	db, pool := open(t, dbtest.Start(t).App, 1)
	require.NoError(t, db.InTenantTx(ctx, newScope(), func(context.Context, pgx.Tx) error { return nil }))
	require.Error(t, db.InTenantTx(ctx, newScope(), func(context.Context, pgx.Tx) error { return errors.New("x") }))

	var org *uuid.UUID
	require.NoError(t, pool.QueryRow(ctx, "SELECT app.current_org_id()").Scan(&org))

	assert.Nil(t, org)
}

func TestTenantTxRefusesMissingScope(t *testing.T) {
	db, _ := open(t, dbtest.Start(t).App, 1)
	called := false

	for _, scope := range []database.Scope{{}, {OrganizationID: uuid.New()}, {UserID: uuid.New()}} {
		err := db.InTenantTx(context.Background(), scope, func(context.Context, pgx.Tx) error {
			called = true
			return nil
		})
		assert.ErrorIs(t, err, database.ErrMissingScope)
	}
	assert.False(t, called)
}

func TestTenantTxRollsBackOnErrorAndPanic(t *testing.T) {
	ctx := context.Background()
	owner, pool := open(t, dbtest.Start(t).Owner, 1) // one connection: a leaked transaction would block the next query
	createTable := func(ctx context.Context, tx pgx.Tx) {
		_, err := tx.Exec(ctx, "CREATE TABLE should_not_exist (id int)")
		require.NoError(t, err)
	}
	failure := errors.New("business rule failed")

	err := owner.InTenantTx(ctx, newScope(), func(ctx context.Context, tx pgx.Tx) error {
		createTable(ctx, tx)
		return failure
	})
	assert.ErrorIs(t, err, failure)
	assert.Panics(t, func() {
		_ = owner.InTenantTx(ctx, newScope(), func(ctx context.Context, tx pgx.Tx) error {
			createTable(ctx, tx)
			panic("bug")
		})
	})

	var table *string
	require.NoError(t, pool.QueryRow(ctx, "SELECT to_regclass('should_not_exist')::text").Scan(&table))
	assert.Nil(t, table)
}

func TestTenantTxRetriesOnlyTransientFailures(t *testing.T) {
	db, _ := open(t, dbtest.Start(t).App, 1)
	run := func(failures int, code string) (attempts int, err error) {
		err = db.InTenantTx(context.Background(), newScope(), func(context.Context, pgx.Tx) error {
			attempts++
			if attempts <= failures {
				return &pgconn.PgError{Code: code}
			}
			return nil
		})
		return attempts, err
	}

	attempts, err := run(2, "40P01") // deadlock, recovers
	assert.NoError(t, err)
	assert.Equal(t, 3, attempts)

	attempts, err = run(99, "40001") // serialization failure, never recovers
	assert.ErrorIs(t, err, database.ErrBusy)
	assert.Equal(t, 3, attempts)

	attempts, err = run(99, "55P03") // lock timeout: already waited, so do not retry
	assert.ErrorIs(t, err, database.ErrBusy)
	assert.Equal(t, 1, attempts)

	attempts, err = run(99, "23505") // unique violation: a real answer, not a glitch
	assert.Error(t, err)
	assert.NotErrorIs(t, err, database.ErrBusy)
	assert.Equal(t, 1, attempts)
}

func TestServiceRolesAreRestricted(t *testing.T) {
	ctx := context.Background()
	urls := dbtest.Start(t)
	for role, url := range map[string]string{"bf_app": urls.App, "bf_worker": urls.Worker} {
		t.Run(role, func(t *testing.T) {
			_, pool := open(t, url, 1)
			var isSuper, bypassesRLS, canCreate, inDefiner bool
			require.NoError(t, pool.QueryRow(ctx, `SELECT rolsuper, rolbypassrls,
				has_schema_privilege(current_user, 'public', 'CREATE') OR has_schema_privilege(current_user, 'app', 'CREATE'),
				pg_has_role(current_user, 'bf_definer', 'MEMBER')
				FROM pg_roles WHERE rolname = current_user`).Scan(&isSuper, &bypassesRLS, &canCreate, &inDefiner))
			assert.False(t, isSuper || bypassesRLS || canCreate || inDefiner)

			var lockTimeout string
			require.NoError(t, pool.QueryRow(ctx, "SHOW lock_timeout").Scan(&lockTimeout))
			assert.Equal(t, "5s", lockTimeout)
		})
	}
}

func TestOpenFailsFastWithoutLeakingThePassword(t *testing.T) {
	_, err := database.Open(context.Background(), "postgres://bf_app:hunter2@127.0.0.1:1/db?connect_timeout=1", 1)

	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hunter2")
}

// Lists have optional filters. With one general plan for all of them, PostgreSQL reads a
// company's whole history to find a single row (see docs/architecture/LOAD_TEST.md).
func TestQueriesArePlannedForTheirFilters(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, dbtest.Start(t).App, 1)
	require.NoError(t, err)
	t.Cleanup(db.Close)

	var mode string
	require.NoError(t, db.InTenantTx(ctx, newScope(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SHOW plan_cache_mode").Scan(&mode)
	}))

	assert.Equal(t, "force_custom_plan", mode)
}
