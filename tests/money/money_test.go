package money_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/money"
	"bureauflow/tests/dbtest"
)

func TestLine(t *testing.T) {
	for name, c := range map[string]struct {
		quantity string
		price    int64
		tax      int
		want     money.Totals
	}{
		"whole":              {"100", 5000, 500, money.Totals{Net: 500_000, Tax: 25_000, Gross: 525_000}},
		"half rounds up":     {"2.5", 333, 0, money.Totals{Net: 833, Gross: 833}},
		"below half is cut":  {"0.001", 1499, 0, money.Totals{Net: 1, Gross: 1}},
		"tax half rounds up": {"1", 10, 500, money.Totals{Net: 10, Tax: 1, Gross: 11}},
		"tax below half":     {"1", 9, 500, money.Totals{Net: 9, Tax: 0, Gross: 9}},
		"largest":            {"1", money.Max, 0, money.Totals{Net: money.Max, Gross: money.Max}},
	} {
		t.Run(name, func(t *testing.T) {
			quantity, err := money.ParseQuantity(c.quantity)
			require.NoError(t, err)

			got, err := money.Line(quantity, c.price, c.tax)

			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestTooLarge(t *testing.T) {
	quantity, err := money.ParseQuantity("99999999999.999")
	require.NoError(t, err)
	_, err = money.Line(quantity, money.Max, 10_000)
	assert.ErrorIs(t, err, money.ErrTooLarge)
	_, err = money.Line(1000, money.Max, 1)
	assert.ErrorIs(t, err, money.ErrTooLarge, "tax pushes it over")
	_, err = money.Totals{Gross: money.Max}.Add(money.Totals{Gross: 1})
	assert.ErrorIs(t, err, money.ErrTooLarge)
}

func TestParseQuantityRefuses(t *testing.T) {
	for _, text := range []string{"", ".5", "0", "0.000", "-1", "+1", "1.2345", "1e3", "1,5", " 1", "1.2.3", "٣", "99999999999999999999"} {
		_, err := money.ParseQuantity(text)
		assert.ErrorIs(t, err, money.ErrQuantity, "%q", text)
	}
}

func TestFormat(t *testing.T) {
	for minor, want := range map[int64]string{
		0: "AED 0.00", 5: "AED 0.05", 99_999: "AED 999.99", 100_000: "AED 1,000.00", 123_456_789: "AED 1,234,567.89",
	} {
		assert.Equal(t, want, money.Format(minor))
	}
}

// Go and PostgreSQL must round alike, because table checks repeat the calculation.
func TestRoundingAgreesWithPostgreSQL(t *testing.T) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbtest.Start(t).App)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(ctx)) }()
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 1))

	for range 3000 {
		text := fmt.Sprintf("%d.%03d", random.Int64N(5_000), 1+random.IntN(999))
		price, tax := 1+random.Int64N(1_000_000), random.IntN(10_001)
		quantity, err := money.ParseQuantity(text)
		require.NoError(t, err)
		got, err := money.Line(quantity, price, tax)
		require.NoError(t, err)

		var want money.Totals
		err = conn.QueryRow(ctx, `SELECT net::bigint, round(net * $3::int / 10000)::bigint
			FROM (SELECT round($1::text::numeric * $2::bigint) AS net) n`, text, price, tax).Scan(&want.Net, &want.Tax)
		require.NoError(t, err)
		want.Gross = want.Net + want.Tax

		require.Equal(t, want, got, "%s x %d at %d", text, price, tax)
	}
}
