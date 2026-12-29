package api_test

// Shared steps for tests about receipts, invoices and payments.

import (
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/platform/money"
)

// works is a shop with people who receive goods and pay invoices.
type works struct {
	shop
	Receiver, Payer member
}

func (h *harness) works(budget int64) works {
	h.t.Helper()
	w := works{shop: h.shop(budget)}
	w.Receiver = w.join(h.person("receiver"), "receiver")
	w.Payer = w.join(h.person("payer"), "payment_recorder")
	w.assign(w.Engineer, w.Manager, w.Receiver)
	return w
}

func today() string { return time.Now().UTC().Format(time.DateOnly) }

// item is one line of an order.
type item struct {
	Quantity string
	Price    int64
	Tax      int
}

// issued returns an issued order for these items at the requested prices.
func (w works) issued(items ...item) string {
	w.h.t.Helper()
	body := requisitionBody(w.Project, w.Category, 1)
	lines := make([]object, len(items))
	for i, it := range items {
		lines[i] = object{"description": "Item", "unit": "m", "quantity": it.Quantity, "unit_price_minor": it.Price, "tax_rate_bps": it.Tax}
	}
	body["lines"] = lines
	requisition := w.h.must(201, w.call(w.Engineer.person, "POST", "/requisitions", body)).id()
	submitted := w.h.must(200, w.submit(w.Engineer.person, requisition))
	w.h.must(200, w.decide(w.Manager.person, lastTask(submitted), "approve"))
	offers := make([]object, len(items))
	for i, it := range items {
		line := submitted.data()["lines"].([]any)[i].(object)["id"]
		offers[i] = object{"requisition_line_id": line, "unit_price_minor": it.Price, "tax_rate_bps": it.Tax}
	}
	quotation := w.h.must(201, w.buy("POST", "/requisitions/"+requisition+"/quotations",
		object{"supplier_id": w.Supplier, "delivery_date": "2027-04-01", "lines": offers})).id()
	w.h.must(200, w.buy("POST", "/quotations/"+quotation+"/record", object{"version": 1}))
	w.h.must(200, w.choose(quotation))
	order := w.h.must(201, w.order(quotation)).id()
	w.h.must(200, w.decide(w.Finance.person, lastTask(w.h.must(200, w.submitOrder(order))), "approve"))
	w.h.must(200, w.issue(order))
	return order
}

func (w works) orderData(id string) object {
	w.h.t.Helper()
	return w.h.must(200, w.buy("GET", "/purchase-orders/"+id, nil)).data()
}

func (w works) orderLines(id string) []object {
	w.h.t.Helper()
	raw := w.orderData(id)["lines"].([]any)
	lines := make([]object, len(raw))
	for i, line := range raw {
		lines[i] = line.(object)
	}
	return lines
}

// receiptBody accepts these quantities, line by line. An empty text leaves the line out.
func (w works) receiptBody(order string, accepted ...string) object {
	w.h.t.Helper()
	var lines []object
	for i, line := range w.orderLines(order)[:len(accepted)] {
		if accepted[i] != "" {
			lines = append(lines, object{"purchase_order_line_id": line["id"], "accepted_quantity": accepted[i]})
		}
	}
	return object{"received_on": today(), "delivery_note": "DN-1", "lines": lines}
}

func (w works) receiving(method, path string, body any) response {
	return w.call(w.Receiver.person, method, path, body)
}

func (w works) draftReceipt(order string, accepted ...string) string {
	w.h.t.Helper()
	return w.h.must(201, w.receiving("POST", "/purchase-orders/"+order+"/receipts", w.receiptBody(order, accepted...))).id()
}

func (w works) post(receipt string) response {
	return w.receiving("POST", "/receipts/"+receipt+"/post", object{"version": 1})
}

func (w works) reverseReceipt(receipt string) response {
	return w.receiving("POST", "/receipts/"+receipt+"/reverse", object{"reason": "wrong order"})
}

func (w works) receive(order string, accepted ...string) string {
	w.h.t.Helper()
	id := w.draftReceipt(order, accepted...)
	w.h.must(200, w.post(id))
	return id
}

// billBody is a correct invoice for these quantities, line by line.
func (w works) billBody(order string, quantities ...string) object {
	w.h.t.Helper()
	var lines []object
	var total money.Totals
	for i, line := range w.orderLines(order)[:len(quantities)] {
		if quantities[i] == "" {
			continue
		}
		quantity, err := money.ParseQuantity(quantities[i])
		require.NoError(w.h.t, err)
		price, tax := int64(line["unit_price_minor"].(float64)), int(line["tax_rate_bps"].(float64))
		totals, err := money.Line(quantity, price, tax)
		require.NoError(w.h.t, err)
		total, err = total.Add(totals)
		require.NoError(w.h.t, err)
		lines = append(lines, object{
			"purchase_order_line_id": line["id"], "quantity": quantities[i], "unit": line["unit"], "unit_price_minor": price, "tax_rate_bps": tax,
		})
	}
	return object{
		"purchase_order_id": order, "supplier_number": "INV-" + uuid.NewString()[:8], "invoice_date": today(),
		"stated_net_minor": total.Net, "stated_tax_minor": total.Tax, "stated_gross_minor": total.Gross, "lines": lines,
	}
}

// billable is what was accepted but not invoiced, or nothing if it is worth no fils.
func (w works) billable(line object) string {
	w.h.t.Helper()
	parse := func(key string) money.Quantity {
		quantity, err := money.ParseQuantityOrZero(line[key].(string))
		require.NoError(w.h.t, err)
		return quantity
	}
	rest := parse("accepted_quantity") - parse("invoiced_quantity")
	totals, err := money.Line(rest, int64(line["unit_price_minor"].(float64)), 0)
	require.NoError(w.h.t, err)
	if totals.Net == 0 {
		return ""
	}
	return rest.String()
}

func (w works) enter(body object) response { return w.call(w.Payer.person, "POST", "/invoices", body) }

// finance acts as the person who authorizes invoices.
func (w works) finance(method, path string, body any) response {
	return w.call(w.Finance.person, method, path, body)
}

func (w works) match(invoice string) response {
	return w.call(w.Payer.person, "POST", "/invoices/"+invoice+"/match", nil)
}

func (w works) authorizeInvoice(invoice string) response {
	return w.finance("POST", "/invoices/"+invoice+"/authorize", nil)
}

func (w works) reverseInvoice(invoice string) response {
	return w.finance("POST", "/invoices/"+invoice+"/reverse", object{"reason": "wrong price"})
}

func (w works) voidInvoice(invoice string) response {
	return w.call(w.Payer.person, "POST", "/invoices/"+invoice+"/void", object{"reason": "sent twice"})
}

func (w works) matched(order string, quantities ...string) string {
	w.h.t.Helper()
	id := w.h.must(201, w.enter(w.billBody(order, quantities...))).id()
	require.Equal(w.h.t, "MATCHED", w.h.must(200, w.match(id)).data()["state"])
	return id
}

func (w works) authorized(order string, quantities ...string) string {
	w.h.t.Helper()
	id := w.matched(order, quantities...)
	w.h.must(200, w.authorizeInvoice(id))
	return id
}

func (w works) invoice(id string) object {
	w.h.t.Helper()
	return w.h.must(200, w.finance("GET", "/invoices/"+id, nil)).data()
}

func (w works) pay(invoice string, amount int64, reference string) response {
	return w.call(w.Payer.person, "POST", "/invoices/"+invoice+"/payments",
		object{"amount_minor": amount, "paid_on": today(), "reference": reference})
}

func (w works) reversePayment(payment string) response {
	return w.call(w.Payer.person, "POST", "/payments/"+payment+"/reverse", object{"reason": "bounced"})
}

func (w works) shortClose(order string) response {
	return w.buy("POST", "/purchase-orders/"+order+"/short-close", object{"reason": "supplier stopped"})
}

func (w works) closeOrder(order string) response {
	return w.buy("POST", "/purchase-orders/"+order+"/close", nil)
}
