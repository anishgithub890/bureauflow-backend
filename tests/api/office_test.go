package api_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// office is a company ready to buy: one project and category with an approved budget.
type office struct {
	company
	Engineer, Manager, Finance, Finance2 member
	Project, Category, Budget            string
}

func (h *harness) office(budget int64) office {
	h.t.Helper()
	o := office{company: h.company("acme")}
	o.Engineer = o.join(h.person("engineer"), "requester")
	o.Manager = o.join(h.person("manager"), "project_manager")
	o.Finance = o.join(h.person("finance"), "finance_approver")
	o.Finance2 = o.join(h.person("finance2"), "finance_approver")
	o.Project = o.project("P1")
	o.assign(o.Engineer, o.Manager)
	o.Category = h.must(201, o.call(o.Admin, "POST", "/cost-categories", object{"name": "Electrical"})).id()
	o.Budget = h.must(201, o.call(o.Finance.person, "POST", "/budgets",
		object{"project_id": o.Project, "cost_category_id": o.Category})).id()
	if budget > 0 {
		o.allocate(budget)
	}
	return o
}

func (o office) assign(members ...member) {
	o.h.t.Helper()
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.ID
	}
	o.setMembers(o.Project, ids...)
}

func (o office) propose(amount int64) string {
	o.h.t.Helper()
	return o.h.must(201, o.call(o.Finance.person, "POST", "/budgets/"+o.Budget+"/adjustments",
		object{"amount_minor": amount, "reason": "plan"})).id()
}

func (o office) allocate(amount int64) {
	o.h.t.Helper()
	o.h.must(200, o.call(o.Finance2.person, "POST", "/budget-adjustments/"+o.propose(amount)+"/approve", nil))
}

// requisitionBody asks for one item without tax, so gross equals price.
func requisitionBody(project, category string, price int64) object {
	return object{
		"project_id": project, "cost_category_id": category, "required_date": "2027-03-01", "justification": "Needed",
		"lines": []object{{"description": "Cable", "unit": "m", "quantity": "1", "unit_price_minor": price, "tax_rate_bps": 0}},
	}
}

func (o office) draft(p person, price int64) string {
	o.h.t.Helper()
	return o.h.must(201, o.call(p, "POST", "/requisitions", requisitionBody(o.Project, o.Category, price))).id()
}

func (o office) submit(p person, id string) response {
	o.h.t.Helper()
	return o.call(p, "POST", "/requisitions/"+id+"/submit", object{"version": 1})
}

// submitted creates and submits a requisition and returns it with its first task.
func (o office) submitted(price int64) (id, task string) {
	o.h.t.Helper()
	id = o.draft(o.Engineer.person, price)
	r := o.h.must(200, o.submit(o.Engineer.person, id))
	return id, lastTask(r)
}

func lastTask(requisition response) string {
	approvals := requisition.data()["approvals"].([]any)
	return approvals[len(approvals)-1].(object)["id"].(string)
}

func (o office) requisition(id string) object {
	o.h.t.Helper()
	return o.h.must(200, o.call(o.Engineer.person, "GET", "/requisitions/"+id, nil)).data()
}

func (o office) decide(p person, task, verb string) response {
	o.h.t.Helper()
	return o.call(p, "POST", "/approval-tasks/"+task+"/"+verb, object{"reason": "because"})
}

type balance struct{ Allocated, Reserved, Committed, Spent, Available int64 }

func (o office) balance() balance {
	o.h.t.Helper()
	budgets := o.h.must(200, o.call(o.Finance.person, "GET", "/budgets?project_id="+o.Project, nil)).list()
	require.Len(o.h.t, budgets, 1)
	amount := func(key string) int64 { return int64(budgets[0][key].(float64)) }
	return balance{amount("allocated_minor"), amount("reserved_minor"), amount("committed_minor"), amount("spent_minor"), amount("available_minor")}
}

// requireLedgerMatches compares every cached total with the ledger. The database keeps
// them equal; this proves it for whatever the test has just done.
func (h *harness) requireLedgerMatches(t *testing.T) {
	t.Helper()
	for name, sql := range map[string]string{
		"budgets": `SELECT count(*) FROM budgets b LEFT JOIN (
			SELECT budget_id, sum(allocated_delta) a, sum(reserved_delta) r, sum(committed_delta) c, sum(spent_delta) s
			FROM budget_movements GROUP BY budget_id) m ON m.budget_id = b.id
			WHERE (b.allocated_minor, b.reserved_minor, b.committed_minor, b.spent_minor)
			  IS DISTINCT FROM (coalesce(a, 0), coalesce(r, 0), coalesce(c, 0), coalesce(s, 0))`,
		"requisitions": `SELECT count(*) FROM requisitions r LEFT JOIN (
			SELECT requisition_id, sum(reserved_delta) d FROM budget_movements GROUP BY requisition_id) m ON m.requisition_id = r.id
			WHERE r.reserved_minor <> coalesce(d, 0)
			   OR CASE WHEN r.state = 'IN_REVIEW' THEN r.reserved_minor <> r.gross_minor
			           WHEN r.state = 'APPROVED' THEN r.reserved_minor < r.gross_minor -- a dearer quote reserves more
			           ELSE r.reserved_minor <> 0 END`,
		"commitments": `SELECT count(*) FROM budgets b LEFT JOIN (
			SELECT po.budget_id, sum(l.committed_minor) c FROM purchase_orders po
			JOIN purchase_order_lines l ON l.purchase_order_id = po.id GROUP BY po.budget_id) o ON o.budget_id = b.id
			WHERE b.committed_minor <> coalesce(c, 0)`,
		"order totals": `SELECT count(*) FROM purchase_orders po WHERE po.gross_minor <>
			(SELECT sum(gross_minor) FROM purchase_order_lines l WHERE l.purchase_order_id = po.id)`,
		"order lines and receipts": `SELECT count(*) FROM purchase_order_lines p WHERE p.accepted_qty <> (
			SELECT coalesce(sum(l.accepted_qty), 0) FROM goods_receipt_lines l JOIN goods_receipts g ON g.id = l.goods_receipt_id
			WHERE l.purchase_order_line_id = p.id AND g.state = 'POSTED')`,
		"order lines and invoices": `SELECT count(*) FROM purchase_order_lines p WHERE p.invoiced_qty <> (
			SELECT coalesce(sum(l.quantity), 0) FROM invoice_lines l JOIN invoices i ON i.id = l.invoice_id
			WHERE l.purchase_order_line_id = p.id AND i.state IN ('AUTHORIZED', 'PARTIALLY_PAID', 'PAID'))`,
		"receipt allocations": `SELECT count(*) FROM goods_receipt_lines l WHERE l.allocated_qty <> (
			SELECT coalesce(sum(a.quantity), 0) FROM invoice_receipt_allocations a
			WHERE a.goods_receipt_line_id = l.id AND a.released_at IS NULL)`,
		"invoice allocations": `SELECT count(*) FROM invoice_lines l JOIN invoices i ON i.id = l.invoice_id
			WHERE (SELECT coalesce(sum(a.quantity), 0) FROM invoice_receipt_allocations a
				WHERE a.invoice_line_id = l.id AND a.released_at IS NULL)
			  <> CASE WHEN i.state IN ('AUTHORIZED', 'PARTIALLY_PAID', 'PAID') THEN l.quantity ELSE 0 END`,
		"payments": `SELECT count(*) FROM invoices i WHERE i.paid_minor <> (SELECT coalesce(sum(amount_minor), 0)
			FROM payment_records p WHERE p.invoice_id = i.id AND p.state = 'RECORDED')`,
		"spending": `SELECT count(*) FROM budgets b WHERE b.spent_minor <> (SELECT coalesce(sum(i.gross_minor), 0)
			FROM invoices i JOIN purchase_orders po ON po.id = i.purchase_order_id
			WHERE po.budget_id = b.id AND i.state IN ('AUTHORIZED', 'PARTIALLY_PAID', 'PAID'))`,
		"finished orders": `SELECT count(*) FROM purchase_orders po WHERE state IN ('CLOSED', 'CANCELLED') AND EXISTS (
			SELECT 1 FROM purchase_order_lines l WHERE l.purchase_order_id = po.id AND l.committed_minor <> 0)`,
	} {
		var wrong int
		require.NoError(t, h.admin.QueryRow(context.Background(), sql).Scan(&wrong))
		assert.Zero(t, wrong, "%s whose totals differ from the ledger", name)
	}
}

func (h *harness) count(table, where string, args ...any) (n int) {
	h.t.Helper()
	require.NoError(h.t, h.admin.QueryRow(context.Background(),
		fmt.Sprintf("SELECT count(*) FROM %s WHERE %s", table, where), args...).Scan(&n))
	return n
}
