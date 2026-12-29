package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/openapi"
	"bureauflow/tests/dbtest"
)

// validBodies holds a well-formed body for every tenant operation that needs one.
func validBodies(id string) map[string]object {
	return map[string]object{
		"SetMemberRoles":     {"roles": []string{"requester"}},
		"CreateInvitation":   {"email": "x@example.test", "roles": []string{"requester"}},
		"CreateProject":      {"code": "X1", "name": "X"},
		"SetProjectMembers":  {"version": 1, "member_ids": []string{id}},
		"UpdateProject":      {"version": 1, "name": "X"},
		"UpdateSite":         {"name": "X"},
		"UpdateCostCategory": {"name": "X"},
		"CreateSite":         {"project_id": id, "name": "X"},
		"CreateCostCategory": {"name": "X"},

		"CreateBudget":            {"project_id": id, "cost_category_id": id},
		"ProposeBudgetAdjustment": {"amount_minor": 100, "reason": "X"},
		"RejectBudgetAdjustment":  {"reason": "X"},
		"CreateRequisition":       requisitionBody(id, id, 100),
		"UpdateRequisition":       {"version": 1},
		"SubmitRequisition":       {"version": 1},
		"CancelRequisition":       {"reason": "X"},
		"PublishWorkflowVersion":  {"steps": []object{{"name": "X", "role": "project_manager"}}},
		"ApproveTask":             {},
		"RejectTask":              {"reason": "X"},

		"UpdateOrganization":  {"version": 1, "address": "X"},
		"CreateSupplier":      {"code": "X", "name": "X"},
		"UpdateSupplier":      {"version": 1, "name": "X"},
		"CreateQuotation":     {"supplier_id": id, "lines": []object{}},
		"UpdateQuotation":     {"version": 1, "terms": "X"},
		"RecordQuotation":     {"version": 1},
		"SelectQuotation":     {"reason": "X"},
		"CreatePurchaseOrder": {"quotation_id": id},
		"UpdatePurchaseOrder": {"version": 1, "notes": "X"},

		"ShortClosePurchaseOrder": {"reason": "X"},
		"CreateReceipt":           {"received_on": "2026-01-01", "lines": []object{{"purchase_order_line_id": id, "accepted_quantity": "1"}}},
		"UpdateReceipt":           {"version": 1, "remarks": "X"},
		"PostReceipt":             {"version": 1},
		"ReverseReceipt":          {"reason": "X"},
		"CreateInvoice": {
			"purchase_order_id": id, "supplier_number": "X", "invoice_date": "2026-01-01",
			"stated_net_minor": 1, "stated_tax_minor": 0, "stated_gross_minor": 1,
			"lines": []object{{"purchase_order_line_id": id, "quantity": "1", "unit": "m", "unit_price_minor": 1, "tax_rate_bps": 0}},
		},
		"UpdateInvoice":       {"version": 1, "supplier_number": "X"},
		"VoidInvoice":         {"reason": "X"},
		"ReverseInvoice":      {"reason": "X"},
		"RecordPayment":       {"amount_minor": 1, "paid_on": "2026-01-01", "reference": "X"},
		"ReversePayment":      {"reason": "X"},
		"SubmitPurchaseOrder": {"version": 1},
		"CancelPurchaseOrder": {"reason": "X"},

		"CreateRequisitionComment":   {"body": "X"},
		"CreatePurchaseOrderComment": {"body": "X"},
		"CreateInvoiceComment":       {"body": "X"},

		"InitiateAttachment": {"subject_type": "INVOICE", "subject_id": uuid.NewString(), "file_name": "x.pdf", "size_bytes": 1},
	}
}

func usesTenant(item *openapi3.PathItem) bool {
	for _, p := range item.Parameters {
		if p.Value.Name == "X-Organization-Id" {
			return true
		}
	}
	return false
}

// N01, FR15: an outsider gets the same 404 from every tenant route, whether or not the
// organization exists. Routes come from the contract, so a new one cannot be forgotten.
func TestEveryTenantRouteIsClosedToOutsiders(t *testing.T) {
	h := newHarness(t)
	acme, rival := h.company("acme"), h.company("rival")
	project := acme.project("P1")
	insider := acme.call(acme.Admin, "GET", "/sites?project_id="+project, nil)
	require.Equal(t, 200, insider.Status)
	spec, err := openapi.GetSpec()
	require.NoError(t, err)
	bodies := validBodies(project)
	tested := 0

	for path, item := range spec.Paths.Map() {
		if !usesTenant(item) {
			continue
		}
		for method, operation := range item.Operations() {
			t.Run(operation.OperationID, func(t *testing.T) {
				var body any
				if operation.RequestBody != nil {
					known, ok := bodies[operation.OperationID]
					require.True(t, ok, "add a valid body for this operation to validBodies")
					body = known
				}
				url := strings.ReplaceAll(path, "{id}", project)
				if operation.OperationID == "ListSites" {
					url += "?project_id=" + project
				}
				// Each caller is new, so the strict invitation limit is not reached.
				outsider := h.person("outsider")

				rivalAdmin := h.call(rival.Admin.Token, acme.ID, method, url, body)
				noMember := h.call(outsider.Token, acme.ID, method, url, body)
				noTenant := h.call(outsider.Token, uuid.NewString(), method, url, body)

				for _, r := range []response{rivalAdmin, noMember, noTenant} {
					assert.Equal(t, http.StatusNotFound, r.Status, r.Raw)
					assert.Equal(t, "not_found", r.code())
					assert.NotContains(t, r.Body, "detail")
				}
				assert.Equal(t, 401, h.call("", acme.ID, method, url, body).Status)
				assert.Equal(t, 400, h.call(outsider.Token, "", method, url, body).Status)
			})
			tested++
		}
	}
	assert.GreaterOrEqual(t, tested, 102)
}

// FR02, N01: inside one's own tenant, another tenant's IDs behave as if they did not exist.
func TestForeignIDsLookMissing(t *testing.T) {
	h := newHarness(t)
	acme, rival := h.company("acme"), h.company("rival")
	theirProject, ownProject := rival.project("P1"), acme.project("P1")
	theirMember := rival.memberID(rival.Admin.Email)
	do := func(method, path string, body any) response { return acme.call(acme.Admin, method, path, body) }

	for name, r := range map[string]response{
		"set roles":       do("PUT", "/members/"+theirMember+"/roles", object{"roles": []string{"requester"}}),
		"revoke":          do("POST", "/members/"+theirMember+"/revoke", nil),
		"project members": do("PUT", "/projects/"+theirProject+"/members", object{"version": 1, "member_ids": []string{}}),
		"list sites":      do("GET", "/sites?project_id="+theirProject, nil),
		"create site":     do("POST", "/sites", object{"project_id": theirProject, "name": "X"}),
	} {
		assert.Equal(t, 404, r.Status, name)
	}
	assign := do("PUT", "/projects/"+ownProject+"/members", object{"version": 1, "member_ids": []string{theirMember}})
	assert.Equal(t, 422, assign.Status)
	assert.Empty(t, h.must(200, do("GET", "/audit-logs?entity_id="+theirProject, nil)).list())
	assert.Len(t, h.must(200, do("GET", "/projects", nil)).list(), 1)
}

// N02: the database refuses on its own, even if the Go checks were wrong.
func TestDatabaseIsolatesTenantsByItself(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	acme, rival := h.company("acme"), h.company("rival")
	acme.project("P1")
	rivalProject := rival.project("P1")
	conn, err := pgx.Connect(ctx, dbtest.Start(t).App)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(ctx)) }()
	as := func(organization, sql string, args ...any) (rows int64, err error) {
		tx, err := conn.Begin(ctx)
		require.NoError(t, err)
		defer func() { require.NoError(t, tx.Rollback(ctx)) }()
		_, err = tx.Exec(ctx, "SELECT set_config('app.org_id', $1, true)", organization)
		require.NoError(t, err)
		tag, err := tx.Exec(ctx, sql, args...)
		return tag.RowsAffected(), err
	}

	for _, table := range tenantTables(t, h) {
		rows, err := as(acme.ID, "SELECT 1 FROM "+table+" WHERE organization_id = $1", rival.ID)
		assert.NoError(t, err, table)
		assert.Zero(t, rows, "%s shows another tenant", table)
		rows, err = as("", "SELECT 1 FROM "+table)
		assert.NoError(t, err, table)
		assert.Zero(t, rows, "%s is readable without a tenant", table)
	}
	_, err = as(acme.ID, "INSERT INTO cost_categories (id, organization_id, name) VALUES ($1, $2, 'x')", uuid.New(), rival.ID)
	assert.ErrorContains(t, err, "row-level security")
	_, err = as(acme.ID, "INSERT INTO sites (id, organization_id, project_id, name) VALUES ($1, $2, $3, 'x')", uuid.New(), acme.ID, rivalProject)
	assert.ErrorContains(t, err, "foreign key")
	rows, err := as(acme.ID, "UPDATE projects SET name = 'stolen' WHERE id = $1", rivalProject)
	assert.NoError(t, err)
	assert.Zero(t, rows)
	rows, err = as(acme.ID, "SELECT 1 FROM users")
	assert.NoError(t, err)
	assert.Equal(t, int64(1), rows, "only fellow members are visible")
}

func tenantTables(t *testing.T, h *harness) []string {
	t.Helper()
	rows, err := h.admin.Query(context.Background(), `SELECT c.table_name FROM information_schema.columns c
		WHERE c.table_schema = 'public' AND c.column_name = 'organization_id'
		  AND c.table_name <> 'email_deliveries' -- closed to the API, see TestHistoryCannotBeRewritten
		ORDER BY 1`)
	require.NoError(t, err)
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(tables), 45)
	return tables
}

// N02: read from the catalogue, so a table added later cannot be left unprotected.
func TestEveryTableForcesRowLevelSecurity(t *testing.T) {
	h := newHarness(t)
	rows, err := h.admin.Query(context.Background(), `SELECT relname::text FROM pg_class
		WHERE relkind IN ('r', 'p') AND relnamespace = 'public'::regnamespace
		  AND NOT (relrowsecurity AND relforcerowsecurity) ORDER BY 1`)
	require.NoError(t, err)

	open, err := pgx.CollectRows(rows, pgx.RowTo[string])

	require.NoError(t, err)
	assert.Equal(t, []string{"goose_db_version", "permissions"}, open, "only these hold no tenant data")
}

// N08
func TestHistoryCannotBeRewritten(t *testing.T) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbtest.Start(t).App)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(ctx)) }()

	for _, sql := range []string{
		"UPDATE audit_logs SET action = 'x'", "DELETE FROM audit_logs", "TRUNCATE audit_logs",
		"DELETE FROM memberships", "UPDATE role_permissions SET scope = 'ORG'", "INSERT INTO permissions VALUES ('a.b')",
		"UPDATE users SET email = 'x'",
		"UPDATE budget_movements SET reserved_delta = 0", "DELETE FROM budget_movements",
		"UPDATE approval_actions SET decision = 'APPROVED'", "DELETE FROM approval_actions",
		"UPDATE budgets SET allocated_minor = 1", "UPDATE requisitions SET reserved_minor = 0",
		"UPDATE requisition_lines SET unit_price_minor = 1", "DELETE FROM requisitions",
		"UPDATE workflow_steps SET name = 'x'", "DELETE FROM idempotency_keys", "UPDATE outbox_events SET state = 'DEAD'",
		"UPDATE purchase_order_lines SET unit_price_minor = 1", "DELETE FROM purchase_order_lines", "DELETE FROM purchase_orders",
		"UPDATE purchase_orders SET gross_minor = 1", "UPDATE quotation_lines SET unit_price_minor = 1",
		"UPDATE quotation_selections SET reason = 'x'", "DELETE FROM quotation_selections", "DELETE FROM suppliers",
		"UPDATE goods_receipt_lines SET accepted_qty = 1", "DELETE FROM goods_receipts", "UPDATE po_short_closes SET reason = 'x'",
		"UPDATE invoice_lines SET quantity = 1", "DELETE FROM invoices", "UPDATE invoices SET entered_by = NULL",
		"UPDATE invoice_matches SET result = 'MATCHED'", "DELETE FROM invoice_matches",
		"DELETE FROM invoice_receipt_allocations", "UPDATE invoice_receipt_allocations SET quantity = 1",
		"UPDATE payment_records SET amount_minor = 1", "DELETE FROM payment_records",
		"UPDATE comments SET body = 'x'", "DELETE FROM comments", "UPDATE notifications SET title = 'x'",
		"DELETE FROM notifications", "INSERT INTO notifications (id) VALUES (uuidv7())", "SELECT 1 FROM email_deliveries",
		"DELETE FROM attachments", "UPDATE attachments SET file_name = 'x'", "UPDATE attachments SET rejection_reason = NULL",
		"DELETE FROM attachment_jobs", "UPDATE attachment_jobs SET attempts = 0",
	} {
		_, err := conn.Exec(ctx, sql)
		assert.ErrorContains(t, err, "permission denied", sql)
	}
}

// The database protects purchasing on its own, even if the Go checks were wrong.
func TestDatabaseGuardsPurchasing(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	s := h.shop(100_000)
	issued, _ := s.orderAt("ISSUED", 1_000, 900)
	pending, requisition := s.orderAt("PENDING_APPROVAL", 1_000, 900)
	recorded := s.quoted(s.approved(1_000), 500)
	line := s.requisition(requisition)["lines"].([]any)[0].(object)["id"]
	conn, err := pgx.Connect(ctx, dbtest.Start(t).App)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(ctx)) }()
	refused := func(message, sql string, args ...any) {
		t.Helper()
		tx, err := conn.Begin(ctx)
		require.NoError(t, err)
		defer func() { require.NoError(t, tx.Rollback(ctx)) }()
		_, err = tx.Exec(ctx, "SELECT set_config('app.org_id', $1, true)", s.ID)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, sql, args...)
		assert.ErrorContains(t, err, message, sql)
	}

	refused("invalid purchase order transition", "UPDATE purchase_orders SET state = 'DRAFT' WHERE id = $1", issued)
	refused("is fixed", "UPDATE purchase_orders SET issued_details = '{}' WHERE id = $1", issued)
	refused("editable only in DRAFT", "UPDATE purchase_orders SET notes = 'x' WHERE id = $1", pending)
	refused("check constraint", "UPDATE purchase_orders SET number = 'PO-1' WHERE id = $1", pending)
	refused("check constraint", "UPDATE purchase_order_lines SET committed_minor = gross_minor + 1 WHERE purchase_order_id = $1", issued)
	refused("check constraint", "UPDATE purchase_order_lines SET invoiced_qty = 1 WHERE purchase_order_id = $1", issued)
	refused("is fixed", "UPDATE quotations SET terms = 'x' WHERE id = $1", recorded)
	refused("invalid quotation transition", "UPDATE quotations SET state = 'DRAFT' WHERE id = $1", recorded)
	refused("editable only in DRAFT", "DELETE FROM quotation_lines WHERE quotation_id = $1", recorded)
	addLine := `INSERT INTO quotation_lines (id, organization_id, quotation_id, position, kind, requisition_line_id, description,
		unit, quantity, unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor)
		VALUES (uuidv7(), $1, $2, 1, 'GOODS', $3, 'x', 'm', 7, 1, 0, 7, 0, 7)`
	draft := h.must(201, s.buy("POST", "/requisitions/"+s.approved(100)+"/quotations", object{"supplier_id": s.Supplier, "lines": []object{}})).id()
	refused("must copy a line", addLine, s.ID, draft, line)
}

// The same for receipts, invoices, payments and the ledger.
func TestDatabaseGuardsSettlement(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	w := h.works(1_000_000)
	order, elsewhere := w.issued(item{"10", 100, 0}), w.issued(item{"10", 100, 0})
	receipt := w.receive(order, "10")
	authorized := w.authorized(order, "3")
	matched := w.matched(order, "2") // last, because authorizing outdates other matches
	payment := h.must(201, w.pay(authorized, 100, "TR-1")).id()
	h.must(200, w.reversePayment(payment))
	conn, err := pgx.Connect(ctx, dbtest.Start(t).App)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(ctx)) }()
	refused := func(message, sql string, args ...any) {
		t.Helper()
		tx, err := conn.Begin(ctx)
		require.NoError(t, err)
		defer func() { require.NoError(t, tx.Rollback(ctx)) }()
		_, err = tx.Exec(ctx, "SELECT set_config('app.org_id', $1, true)", w.ID)
		require.NoError(t, err)
		_, err = tx.Exec(ctx, sql, args...)
		assert.ErrorContains(t, err, message, sql)
	}

	refused("invalid receipt transition", "UPDATE goods_receipts SET state = 'DRAFT' WHERE id = $1", receipt)
	refused("is fixed", "UPDATE goods_receipts SET received_on = '2020-01-01' WHERE id = $1", receipt)
	refused("editable only in DRAFT", "DELETE FROM goods_receipt_lines WHERE goods_receipt_id = $1", receipt)
	refused("check constraint", "UPDATE goods_receipt_lines SET allocated_qty = 11 WHERE goods_receipt_id = $1", receipt)
	refused("check constraint", "UPDATE purchase_order_lines SET accepted_qty = 11 WHERE purchase_order_id = $1", order)
	refused("check constraint", "UPDATE purchase_order_lines SET short_closed_qty = 1 WHERE purchase_order_id = $1", order)
	refused("invalid invoice transition", "UPDATE invoices SET state = 'DRAFT' WHERE id = $1", matched)
	refused("invoice_authorized_by_another", "UPDATE invoices SET state = 'AUTHORIZED', authorized_by = entered_by, authorized_at = now() WHERE id = $1", matched)
	refused("matched invoice is fixed", "UPDATE invoices SET stated_net_minor = 1 WHERE id = $1", matched)
	refused("matched invoice is fixed", "UPDATE invoices SET supplier_number = 'x' WHERE id = $1", authorized)
	refused("authorization is fixed", "UPDATE invoices SET authorized_at = now() + interval '1 day' WHERE id = $1", authorized)
	refused("invoice_paid_matches_state", "UPDATE invoices SET paid_minor = 1 WHERE id = $1", authorized)
	refused("invoice_paid_matches_state", "UPDATE invoices SET state = 'PAID', paid_minor = gross_minor + 1 WHERE id = $1", authorized)
	refused("editable only before matching", "DELETE FROM invoice_lines WHERE invoice_id = $1", authorized)
	refused("already reversed", "UPDATE payment_records SET reversal_reason = 'y' WHERE id = $1", payment)
	refused("foreign key", `INSERT INTO goods_receipts (id, organization_id, purchase_order_id, received_on, received_by)
		SELECT uuidv7(), $1, uuidv7(), current_date, entered_by FROM invoices WHERE id = $2`, w.ID, matched)
	draft := w.draftReceipt(elsewhere, "1")
	refused("foreign key", `INSERT INTO goods_receipt_lines (id, organization_id, purchase_order_id, goods_receipt_id,
		purchase_order_line_id, accepted_qty, rejected_qty) VALUES (uuidv7(), $1, $2, $3, $4, 1, 0)`,
		w.ID, elsewhere, draft, w.orderLines(order)[0]["id"])
	refused("foreign key", `INSERT INTO invoices (id, organization_id, purchase_order_id, supplier_id, supplier_number, invoice_date,
		stated_net_minor, stated_tax_minor, stated_gross_minor, net_minor, tax_minor, gross_minor, entered_by)
		SELECT uuidv7(), $1, purchase_order_id, $2, 'x', current_date, 1, 0, 1, 1, 0, 1, entered_by FROM invoices WHERE id = $3`,
		w.ID, w.supplier("SUP-9", "Not on the order"), matched)
	refused("movement_shape", `INSERT INTO budget_movements (id, organization_id, budget_id, movement_type, source_type, source_id, committed_delta, spent_delta, actor_id)
		SELECT uuidv7(), $1, $2, 'RECOGNIZE', 'INVOICE', id, 1, 1, entered_by FROM invoices WHERE id = $3`, w.ID, w.Budget, matched)
}
