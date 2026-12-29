// Package purchaseorder_test checks the arithmetic of orders without a database.
package purchaseorder_test

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/purchaseorder"
)

type quantities = map[uuid.UUID]money.Quantity

func gross(t *testing.T, quantity money.Quantity, line purchaseorder.Line) int64 {
	t.Helper()
	totals, err := money.Line(quantity, line.UnitPriceMinor, line.TaxRateBps)
	require.NoError(t, err)
	return totals.Gross
}

// issued returns an issued order whose lines are fully committed.
func issued(t *testing.T, lines ...purchaseorder.Line) purchaseorder.Order {
	t.Helper()
	order := purchaseorder.Order{ID: uuid.New(), State: "ISSUED", Lines: lines}
	for i := range lines {
		lines[i].ID, lines[i].Position = uuid.New(), i+1
		lines[i].CommittedMinor = gross(t, lines[i].Ordered, lines[i])
	}
	return order
}

func code(t *testing.T, err error) string {
	t.Helper()
	var known *apperr.Error
	require.ErrorAs(t, err, &known)
	return known.Code
}

func TestShortCloseKeepsWhatCanStillBeInvoiced(t *testing.T) {
	order := issued(t, purchaseorder.Line{Ordered: 100_000, UnitPriceMinor: 5_000, TaxRateBps: 500})
	line := order.Lines[0].ID

	_, _, err := order.ShortClose()
	assert.Equal(t, "invalid_state", code(t, err), "nothing accepted: cancel instead")
	order, err = order.Receive(quantities{line: 80_000})
	require.NoError(t, err)
	assert.Equal(t, "PARTIALLY_RECEIVED", order.State)
	order, _, err = order.Invoice(map[uuid.UUID]purchaseorder.Billed{line: {Quantity: 30_000, GrossMinor: 157_500}})
	require.NoError(t, err)

	closed, released, err := order.ShortClose()

	require.NoError(t, err)
	assert.Equal(t, "RECEIVED", closed.State)
	assert.Equal(t, int64(20*5_250), released, "20 that never came")
	assert.Equal(t, int64(50*5_250), closed.CommittedMinor(), "50 accepted but not invoiced")
	assert.Equal(t, "PARTIALLY_RECEIVED", order.State, "the original is unchanged")
	_, err = closed.Close()
	assert.Equal(t, "open_obligations", code(t, err))
	_, err = closed.Receive(quantities{line: 1})
	assert.Equal(t, "invalid_state", code(t, err))
}

// A remainder of goods worth less than half a fils can never be invoiced. It must neither
// keep budget committed nor stop the order from closing.
func TestWorthlessRemainderDoesNotBlockClosing(t *testing.T) {
	order := issued(t, purchaseorder.Line{Ordered: 1_000, UnitPriceMinor: 100})
	line := order.Lines[0].ID
	order, err := order.Receive(quantities{line: 1_000})
	require.NoError(t, err)

	order, billed, err := order.Invoice(map[uuid.UUID]purchaseorder.Billed{line: {Quantity: 996, GrossMinor: 100}})

	require.NoError(t, err)
	assert.Equal(t, int64(100), billed[line].ReleasedMinor)
	assert.Zero(t, order.CommittedMinor())
	order, err = order.Close()
	require.NoError(t, err)
	assert.Equal(t, "CLOSED", order.State)
}

type invoiced map[uuid.UUID]purchaseorder.Billed

// history is one order with the receipts and invoices that are not reversed.
type history struct {
	t        *testing.T
	random   *rand.Rand
	order    purchaseorder.Order
	receipts []quantities
	invoices []invoiced
	spent    int64
}

func (h *history) apply(order purchaseorder.Order, err error) bool {
	if err != nil {
		var known *apperr.Error
		require.True(h.t, errors.As(err, &known), "unexpected failure: %v", err)
		return false
	}
	h.order = order
	return true
}

// part picks some of a quantity, and often all of it.
func (h *history) part(whole money.Quantity) money.Quantity {
	if whole <= 0 || h.random.IntN(3) == 0 {
		return max(whole, 0)
	}
	return money.Quantity(h.random.Int64N(int64(whole) + 1))
}

func (h *history) receive() {
	accepted := quantities{}
	for _, line := range h.order.Lines {
		accepted[line.ID] = h.part(line.Outstanding())
	}
	if h.apply(h.order.Receive(accepted)) {
		h.receipts = append(h.receipts, accepted)
	}
}

func (h *history) giveBack() {
	if len(h.receipts) == 0 {
		return
	}
	i := h.random.IntN(len(h.receipts))
	for _, line := range h.order.Lines {
		if line.Billable() < h.receipts[i][line.ID] {
			return // an invoice uses these goods
		}
	}
	if h.apply(h.order.Return(h.receipts[i])) {
		h.receipts = slices.Delete(h.receipts, i, i+1)
	}
}

func (h *history) invoice(everything bool) {
	billed := invoiced{}
	for _, line := range h.order.Lines {
		quantity := line.Billable()
		if !everything {
			quantity = h.part(quantity)
		}
		if value := gross(h.t, quantity, line); value > 0 {
			billed[line.ID] = purchaseorder.Billed{Quantity: quantity, GrossMinor: value}
		}
	}
	if len(billed) == 0 {
		return
	}
	order, released, err := h.order.Invoice(billed)
	require.NoError(h.t, err)
	var sum int64
	for _, part := range released {
		sum += part.ReleasedMinor
		h.spent += part.GrossMinor
	}
	require.Equal(h.t, h.order.CommittedMinor()-order.CommittedMinor(), sum)
	h.order, h.invoices = order, append(h.invoices, released)
}

func (h *history) reverseInvoice() {
	if len(h.invoices) == 0 {
		return
	}
	i := h.random.IntN(len(h.invoices))
	if h.apply(h.order.ReverseInvoice(h.invoices[i])) {
		for _, part := range h.invoices[i] {
			h.spent -= part.GrossMinor
		}
		h.invoices = slices.Delete(h.invoices, i, i+1)
	}
}

func (h *history) shortClose() {
	order, released, err := h.order.ShortClose()
	if h.apply(order, err) {
		require.GreaterOrEqual(h.t, released, int64(0))
	}
}

// Whatever happens to an order, it can be finished, and then nothing stays committed.
func TestEveryHistoryCanBeSettled(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewPCG(seed, 1))
	closed, largestExcess := 0, int64(0)
	for range 40_000 {
		lines := make([]purchaseorder.Line, 1+random.IntN(3))
		for i := range lines {
			lines[i] = purchaseorder.Line{
				Ordered: money.Quantity(1_000 + random.Int64N(9_000)), UnitPriceMinor: 1 + random.Int64N(400),
				TaxRateBps: []int{0, 500, 1_750}[random.IntN(3)],
			}
		}
		h := &history{t: t, random: random, order: issued(t, lines...)}
		total := h.order.CommittedMinor()
		for range random.IntN(14) {
			[]func(){h.receive, h.receive, h.giveBack, func() { h.invoice(false) }, func() { h.invoice(false) }, h.reverseInvoice, h.shortClose}[random.IntN(7)]()
			for _, line := range h.order.Lines {
				require.GreaterOrEqual(t, line.CommittedMinor, int64(0))
				require.LessOrEqual(t, line.CommittedMinor, gross(t, line.Ordered, line))
				require.True(t, line.Invoiced >= 0 && line.Invoiced <= line.Accepted && line.Outstanding() >= 0, "%+v", line)
			}
		}
		h.shortClose()
		if h.order.State == "ISSUED" {
			continue // nothing accepted: such an order is cancelled
		}
		h.invoice(true)
		order, err := h.order.Close()
		require.NoError(t, err)
		require.Zero(t, order.CommittedMinor())
		largestExcess = max(largestExcess, h.spent-total)
		closed++
	}
	t.Logf("%d orders closed, at most %d fils above the order", closed, largestExcess)
	assert.Greater(t, closed, 20_000)
	assert.Less(t, largestExcess, int64(20), "only rounding may exceed the order")
}
