package purchaseorder

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/money"
)

// Order is what receipts, invoices and closing need to know about an order. Its methods
// calculate and return a changed copy; nothing is stored until Directory.Save.
type Order struct {
	ID, SupplierID, BudgetID uuid.UUID
	State                    string
	Lines                    []Line // by position
}

// Line is an ordered item and what has happened to it.
type Line struct {
	ID                                       uuid.UUID
	Position                                 int
	Description, Unit                        string
	UnitPriceMinor                           int64
	TaxRateBps                               int
	Ordered, Accepted, ShortClosed, Invoiced money.Quantity
	CommittedMinor                           int64
}

// Billed is the part of an order line that one invoice covers.
type Billed struct {
	Quantity      money.Quantity
	GrossMinor    int64
	ReleasedMinor int64 // commitment released on authorization; what a reversal restores
}

// Outstanding is what may still be delivered.
func (l Line) Outstanding() money.Quantity { return l.Ordered - l.ShortClosed - l.Accepted }

// Billable is what was accepted but not invoiced yet.
func (l Line) Billable() money.Quantity { return l.Accepted - l.Invoiced }

func (l Line) worth(quantity money.Quantity) (int64, error) {
	totals, err := money.Line(quantity, l.UnitPriceMinor, l.TaxRateBps)
	if err != nil {
		return 0, fmt.Errorf("value of order line %s: %w", l.ID, err)
	}
	return totals.Gross, nil
}

// Line finds a line by ID.
func (o Order) Line(id uuid.UUID) (Line, bool) {
	i := slices.IndexFunc(o.Lines, func(l Line) bool { return l.ID == id })
	if i < 0 {
		return Line{}, false
	}
	return o.Lines[i], true
}

// CommittedMinor is the budget still committed to the order.
func (o Order) CommittedMinor() (total int64) {
	for _, line := range o.Lines {
		total += line.CommittedMinor
	}
	return total
}

// RequireAwaitingGoods refuses orders that expect no delivery.
func (o Order) RequireAwaitingGoods() error {
	if o.State != stateIssued && o.State != statePartiallyReceived {
		return apperr.Conflict("invalid_state", "This purchase order is not waiting for goods.")
	}
	return nil
}

// RequireOpen refuses orders that are not issued yet, or are closed or cancelled.
func (o Order) RequireOpen() error {
	if o.State != stateReceived {
		if err := o.RequireAwaitingGoods(); err != nil {
			return apperr.Conflict("invalid_state", "This purchase order is not open.")
		}
	}
	return nil
}

// change applies fn to every line and works out the delivery state.
func (o Order) change(fn func(Line) (Line, error)) (Order, error) {
	lines := make([]Line, len(o.Lines))
	accepted, complete := false, true
	for i, line := range o.Lines {
		changed, err := fn(line)
		if err != nil {
			return Order{}, err
		}
		lines[i] = changed
		accepted = accepted || changed.Accepted > 0
		complete = complete && changed.Outstanding() == 0
	}
	o.Lines = lines
	switch {
	case !accepted:
		o.State = stateIssued
	case complete:
		o.State = stateReceived
	default:
		o.State = statePartiallyReceived
	}
	return o, nil
}

// Receive adds accepted goods, by line ID. More than is outstanding is refused.
func (o Order) Receive(accepted map[uuid.UUID]money.Quantity) (Order, error) {
	if err := o.RequireAwaitingGoods(); err != nil {
		return Order{}, err
	}
	var excess []string
	for _, line := range o.Lines {
		if over := accepted[line.ID] - line.Outstanding(); over > 0 {
			excess = append(excess, fmt.Sprintf("line %d by %s %s", line.Position, over, line.Unit))
		}
	}
	if len(excess) > 0 {
		return Order{}, apperr.Rule("over_receipt", "More was accepted than is outstanding: "+strings.Join(excess, ", ")+".")
	}
	return o.change(func(line Line) (Line, error) {
		line.Accepted += accepted[line.ID]
		return line, nil
	})
}

// Return takes back the goods of a reversed receipt. The caller has checked that no
// invoice uses them.
func (o Order) Return(accepted map[uuid.UUID]money.Quantity) (Order, error) {
	if err := o.RequireOpen(); err != nil {
		return Order{}, err
	}
	return o.change(func(line Line) (Line, error) {
		line.Accepted -= accepted[line.ID]
		if line.Accepted < line.Invoiced {
			return Line{}, fmt.Errorf("order line %s would have fewer goods than invoiced", line.ID)
		}
		return line, nil
	})
}

// ShortClose ends the delivery of everything outstanding and returns the commitment that
// is no longer needed. What was accepted but not invoiced stays committed.
func (o Order) ShortClose() (Order, int64, error) {
	if o.State != statePartiallyReceived {
		return Order{}, 0, apperr.Conflict("invalid_state", "Only a partially received order can be short-closed. Cancel it if nothing was accepted.")
	}
	changed, err := o.change(func(line Line) (Line, error) {
		line.ShortClosed += line.Outstanding()
		needed, err := line.worth(line.Billable())
		line.CommittedMinor = min(line.CommittedMinor, needed)
		return line, err
	})
	return changed, o.CommittedMinor() - changed.CommittedMinor(), err
}

// Invoice records authorized quantities, by line ID, and returns them with the commitment
// that each line releases. The caller has checked that the goods were accepted.
func (o Order) Invoice(billed map[uuid.UUID]Billed) (Order, map[uuid.UUID]Billed, error) {
	released := make(map[uuid.UUID]Billed, len(billed))
	changed, err := o.change(func(line Line) (Line, error) {
		part, ok := billed[line.ID]
		if !ok {
			return line, nil
		}
		if part.Quantity > line.Billable() {
			return Line{}, fmt.Errorf("order line %s has fewer goods than invoiced", line.ID)
		}
		line.Invoiced += part.Quantity
		left, err := line.worth(line.Ordered - line.ShortClosed - line.Invoiced)
		if err != nil {
			return Line{}, err
		}
		part.ReleasedMinor = min(part.GrossMinor, line.CommittedMinor)
		if left == 0 { // nothing can be invoiced any more, so no rounding rest may stay behind
			part.ReleasedMinor = line.CommittedMinor
		}
		line.CommittedMinor -= part.ReleasedMinor
		released[line.ID] = part
		return line, nil
	})
	return changed, released, err
}

// ReverseInvoice undoes exactly what Invoice did.
func (o Order) ReverseInvoice(billed map[uuid.UUID]Billed) (Order, error) {
	return o.change(func(line Line) (Line, error) {
		line.Invoiced -= billed[line.ID].Quantity
		line.CommittedMinor += billed[line.ID].ReleasedMinor
		return line, nil
	})
}

// Close refuses while goods or invoices are missing. Payments are checked by the caller.
func (o Order) Close() (Order, error) {
	if o.State != stateReceived {
		return Order{}, apperr.Rule("open_obligations", "Not everything has been received. Receive the rest or short-close the order.")
	}
	for _, line := range o.Lines {
		missing, err := line.worth(line.Billable())
		if err != nil {
			return Order{}, err
		}
		if missing > 0 {
			return Order{}, apperr.Rule("open_obligations", fmt.Sprintf("Line %d has accepted goods that are not invoiced yet.", line.Position))
		}
	}
	if left := o.CommittedMinor(); left != 0 {
		return Order{}, fmt.Errorf("order %s is settled but still has %d fils committed", o.ID, left)
	}
	o.State = stateClosed
	return o, nil
}
