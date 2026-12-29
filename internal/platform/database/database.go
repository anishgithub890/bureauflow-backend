// Package database runs transactions that are always bound to one tenant and user.
package database

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	maxAttempts    = 3
	retryBaseDelay = 10 * time.Millisecond
	pingTimeout    = 5 * time.Second

	codeSerializationFailure = "40001"
	codeDeadlock             = "40P01"
	codeLockTimeout          = "55P03"
	codeUniqueViolation      = "23505"
)

var (
	// ErrMissingScope means a tenant transaction was requested without a tenant or user.
	ErrMissingScope = errors.New("tenant transaction needs an organization and a user")
	// ErrBusy means the rows stayed contended; the caller may try again later.
	ErrBusy = errors.New("database is busy")
)

// Scope identifies on whose behalf a transaction runs. Row-level security relies on it.
type Scope struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
}

// TxFunc is the body of a transaction. It may run more than once, so it must not
// have effects outside the database.
type TxFunc func(ctx context.Context, tx pgx.Tx) error

// DB is a connection pool for one database role.
type DB struct{ pool *pgxpool.Pool }

// New wraps an existing pool. The caller must not query the pool directly outside tests.
func New(pool *pgxpool.Pool) *DB { return &DB{pool: pool} }

// Open connects and verifies the connection.
func Open(ctx context.Context, url string, maxConns int32) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	cfg.MaxConns = maxConns
	// Plan each query for the filters it really has; one shared plan would read far too much.
	cfg.ConnConfig.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	cfg.ConnConfig.Tracer = otelpgx.NewTracer() // records queries, but not their values
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}
	db := New(pool)
	if err := db.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return db, nil
}

// Close waits for connections in use, then closes the pool.
func (db *DB) Close() { db.pool.Close() }

// Stats describes the use of the pool.
func (db *DB) Stats() *pgxpool.Stat { return db.pool.Stat() }

// Ping checks that the database answers.
func (db *DB) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := db.pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

// InTenantTx runs fn in a READ COMMITTED transaction bound to scope. It commits if fn
// succeeds and rolls back otherwise. Deadlocks and serialization failures are retried.
func (db *DB) InTenantTx(ctx context.Context, scope Scope, fn TxFunc) error {
	if scope.OrganizationID == uuid.Nil || scope.UserID == uuid.Nil {
		return ErrMissingScope
	}
	return db.retry(ctx, func() error { return db.run(ctx, scope, fn) })
}

// InUserTx runs fn for a user who has not chosen a tenant. Row-level security then shows
// only the user's own profile, memberships and organizations.
func (db *DB) InUserTx(ctx context.Context, userID uuid.UUID, fn TxFunc) error {
	if userID == uuid.Nil {
		return ErrMissingScope
	}
	return db.retry(ctx, func() error { return db.run(ctx, Scope{UserID: userID}, fn) })
}

// InSystemTx runs fn for one tenant on behalf of the system rather than a user. Only
// background work uses it.
func (db *DB) InSystemTx(ctx context.Context, organizationID uuid.UUID, fn TxFunc) error {
	if organizationID == uuid.Nil {
		return ErrMissingScope
	}
	return db.retry(ctx, func() error { return db.run(ctx, Scope{OrganizationID: organizationID}, fn) })
}

// InAnonymousTx runs fn before the user is known. No tenant data is visible, so it is
// useful only for calling the reviewed lookup functions.
func (db *DB) InAnonymousTx(ctx context.Context, fn TxFunc) error {
	return db.retry(ctx, func() error { return db.run(ctx, Scope{}, fn) })
}

func (db *DB) retry(ctx context.Context, run func() error) error {
	for attempt := 1; ; attempt++ {
		err := run()
		switch code := SQLState(err); {
		case code == codeLockTimeout:
			return fmt.Errorf("%w: %w", ErrBusy, err)
		case code != codeDeadlock && code != codeSerializationFailure:
			return err
		case attempt == maxAttempts:
			return fmt.Errorf("%w after %d attempts: %w", ErrBusy, attempt, err)
		}
		if err := sleep(ctx, backoff(attempt)); err != nil {
			return err
		}
	}
}

func (db *DB) run(ctx context.Context, scope Scope, fn TxFunc) error {
	// BeginFunc also rolls back if fn panics.
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			"SELECT set_config('app.org_id', $1, true), set_config('app.user_id', $2, true)",
			setting(scope.OrganizationID), setting(scope.UserID))
		if err != nil {
			return fmt.Errorf("set tenant context: %w", err)
		}
		return fn(ctx, tx)
	})
}

// setting renders an unknown ID as empty, which the database reads as NULL.
func setting(id uuid.UUID) string {
	if id == uuid.Nil {
		return ""
	}
	return id.String()
}

// IsUniqueViolation reports whether err broke the named unique constraint.
func IsUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == codeUniqueViolation && pgErr.ConstraintName == constraint
}

// SQLState returns the PostgreSQL error code in err, or "".
func SQLState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// backoff grows with each attempt and is randomized so that rivals do not collide again.
func backoff(attempt int) time.Duration {
	ceiling := retryBaseDelay << attempt
	return ceiling/2 + rand.N(ceiling/2) //nolint:gosec // timing jitter, not a secret
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
