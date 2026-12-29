package api_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"bureauflow/internal/budget"
	"bureauflow/tests/dbtest"
)

// A row lock alone lets newcomers overtake: in the load test a few people waited ten seconds
// and got an error, while others were served at once, again and again.
func TestABusyBudgetServesEverybodyInTurn(t *testing.T) {
	const people, turns = 30, 15
	ctx := context.Background()
	o := newHarness(t).office(1_000)
	organization, id := uuid.MustParse(o.ID), uuid.MustParse(o.Budget)
	cfg, err := pgxpool.ParseConfig(dbtest.Start(t).Admin)
	require.NoError(t, err)
	cfg.MaxConns = people
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	var served, longest atomic.Int64 // longest: most others served while one person waited
	turn := func() error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			before := served.Load()
			if err := (budget.Ledger{}).RequireAvailable(ctx, tx, organization, id, 1, true); err != nil {
				return err
			}
			overtaken := served.Add(1) - before - 1
			for seen := longest.Load(); overtaken > seen && !longest.CompareAndSwap(seen, overtaken); seen = longest.Load() {
			}
			time.Sleep(2 * time.Millisecond)
			// Every reservation changes the budget; that is what makes the row lock unfair.
			_, err := tx.Exec(ctx, "UPDATE budgets SET updated_at = clock_timestamp() WHERE id = $1", id)
			return err
		})
	}
	var group errgroup.Group
	for range people {
		group.Go(func() error {
			for range turns {
				if err := turn(); err != nil {
					return err
				}
			}
			return nil
		})
	}

	require.NoError(t, group.Wait())
	assert.LessOrEqual(t, longest.Load(), int64(2*people), "others served while one person waited")
}
