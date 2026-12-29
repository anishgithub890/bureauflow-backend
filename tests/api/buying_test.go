package api_test

// Shared steps for tests about suppliers, quotations and orders.

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// shop is an office with a buyer and one supplier.
type shop struct {
	office
	Buyer    member
	Supplier string
}

func (h *harness) shop(budget int64) shop {
	h.t.Helper()
	s := shop{office: h.office(budget)}
	s.Buyer = s.join(h.person("buyer"), "procurement_officer")
	s.Supplier = s.supplier("SUP-1", "Gulf Cables")
	return s
}

func (s shop) buy(method, path string, body any) response {
	return s.call(s.Buyer.person, method, path, body)
}

func (s shop) supplier(code, name string) string {
	s.h.t.Helper()
	return s.h.must(201, s.buy("POST", "/suppliers", object{"code": code, "name": name})).id()
}

// approved returns an approved requisition for one item at this price.
func (s shop) approved(price int64) string {
	s.h.t.Helper()
	id, task := s.submitted(price)
	s.h.must(200, s.decide(s.Manager.person, task, "approve"))
	return id
}

// quoteBody offers this price for the first line of a requisition.
func (s shop) quoteBody(requisition string, price int64) object {
	s.h.t.Helper()
	line := s.requisition(requisition)["lines"].([]any)[0].(object)["id"]
	return object{
		"supplier_id": s.Supplier, "delivery_date": "2027-04-01",
		"lines": []object{{"requisition_line_id": line, "unit_price_minor": price, "tax_rate_bps": 0}},
	}
}

func (s shop) quoted(requisition string, price int64) string {
	s.h.t.Helper()
	id := s.h.must(201, s.buy("POST", "/requisitions/"+requisition+"/quotations", s.quoteBody(requisition, price))).id()
	s.h.must(200, s.buy("POST", "/quotations/"+id+"/record", object{"version": 1}))
	return id
}

func (s shop) choose(quotation string) response {
	return s.buy("POST", "/quotations/"+quotation+"/select", object{"reason": "best offer"})
}

func (s shop) selected(requisition string, price int64) string {
	s.h.t.Helper()
	id := s.quoted(requisition, price)
	s.h.must(200, s.choose(id))
	return id
}

func (s shop) order(quotation string) response {
	return s.buy("POST", "/purchase-orders", object{"quotation_id": quotation})
}

func (s shop) submitOrder(id string) response {
	s.h.t.Helper()
	version := s.h.must(200, s.buy("GET", "/purchase-orders/"+id, nil)).data()["version"]
	return s.buy("POST", "/purchase-orders/"+id+"/submit-for-approval", object{"version": version})
}

func (s shop) issue(id string) response { return s.buy("POST", "/purchase-orders/"+id+"/issue", nil) }

func (s shop) cancelOrder(id string) response {
	return s.buy("POST", "/purchase-orders/"+id+"/cancel", object{"reason": "changed plans"})
}

// orderAt returns an order that has reached the given state, and its requisition.
func (s shop) orderAt(state string, requested, quoted int64) (order, requisition string) {
	s.h.t.Helper()
	requisition = s.approved(requested)
	order = s.h.must(201, s.order(s.selected(requisition, quoted))).id()
	if state == "DRAFT" {
		return order, requisition
	}
	submitted := s.h.must(200, s.submitOrder(order))
	if state == "PENDING_APPROVAL" {
		return order, requisition
	}
	s.h.must(200, s.decide(s.Finance.person, lastTask(submitted), "approve"))
	if state == "APPROVED" {
		return order, requisition
	}
	s.h.must(200, s.issue(order))
	require.Equal(s.h.t, "ISSUED", state)
	return order, requisition
}

func (h *harness) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	_, err := h.admin.Exec(context.Background(), sql, args...)
	require.NoError(t, err)
}
