// Package database runs transactions that are always bound to one tenant and user.
package database

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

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
	for attempt := 1; ; attempt++ {
		err := db.runTenantTx(ctx, scope, fn)
		switch code := sqlState(err); {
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

func (db *DB) runTenantTx(ctx context.Context, scope Scope, fn TxFunc) error {
	// BeginFunc also rolls back if fn panics.
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			"SELECT set_config('app.org_id', $1, true), set_config('app.user_id', $2, true)",
			scope.OrganizationID.String(), scope.UserID.String())
		if err != nil {
			return fmt.Errorf("set tenant context: %w", err)
		}
		return fn(ctx, tx)
	})
}

func sqlState(err error) string {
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
