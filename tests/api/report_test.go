package api_test

import (
	"context"
	"encoding/csv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (c company) report(p person, path string) object {
	c.h.t.Helper()
	return c.h.must(200, c.call(p, "GET", path, nil)).data()
}

func amounts(allocated, reserved, committed, spent int64) object {
	return object{
		"allocated_minor": float64(allocated), "reserved_minor": float64(reserved), "committed_minor": float64(committed),
		"spent_minor": float64(spent), "available_minor": float64(allocated - reserved - committed - spent),
	}
}

// FR15: each member sees the sections and projects that their lists show.
func TestDashboard(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	h.redis.FlushAll()
	outsider := w.join(h.person("outsider"), "project_manager") // in no project
	order := w.issued(item{"10", 1_000, 0})
	w.receive(order, "4")
	w.authorized(order, "4")
	wrong := w.billBody(order, "1")
	wrong["lines"].([]object)[0]["unit_price_minor"] = 999
	h.must(200, w.match(h.must(201, w.enter(wrong)).id()))
	for _, price := range []int64{100, 200} {
		w.submitted(price)
	}
	w.approved(300)
	h.rewrite(t, `UPDATE requisitions r SET submitted_at = i.completed_at - interval '30 minutes' * row FROM
		(SELECT requisition_id, completed_at, row_number() OVER (ORDER BY completed_at) AS row FROM workflow_instances
		 WHERE organization_id = $1 AND state = 'APPROVED' AND requisition_id IS NOT NULL) i WHERE i.requisition_id = r.id`, w.ID)
	summary := func(p person) object { return w.report(p, "/dashboard/summary") }

	finance := summary(w.Finance.person)
	assert.Equal(t, amounts(1_000_000, 600, 6_000, 4_000), finance["budget"])
	assert.Equal(t, object{
		"in_review_count": 2.0, "late_count": 0.0,
		"approval_time": object{"approved_count": 2.0, "average_minutes": 45.0, "median_minutes": 30.0, "p90_minutes": 60.0},
	}, finance["requisitions"])
	assert.Equal(t, object{"open_count": 1.0, "open_commitment_minor": 6_000.0, "late_delivery_count": 0.0}, finance["purchase_orders"])
	assert.Equal(t, object{"exception_count": 1.0}, finance["invoices"])

	assert.Equal(t, finance["budget"], summary(w.Manager.person)["budget"])
	assert.NotContains(t, summary(w.Manager.person), "invoices")
	requester := summary(w.Engineer.person)
	assert.Len(t, requester, 1, "only their requisitions")
	assert.Equal(t, finance["requisitions"], requester["requisitions"], "all are theirs")
	assert.Len(t, summary(w.Receiver.person), 1)
	assert.Empty(t, summary(w.Admin))
	nothing := summary(outsider.person)
	assert.Equal(t, amounts(0, 0, 0, 0), nothing["budget"])
	assert.Equal(t, object{"in_review_count": 0.0, "late_count": 0.0, "approval_time": object{"approved_count": 0.0}}, nothing["requisitions"])
	assert.Equal(t, object{"open_count": 0.0, "open_commitment_minor": 0.0, "late_delivery_count": 0.0}, nothing["purchase_orders"])

	h.rewrite(t, "UPDATE workflow_instances SET completed_at = completed_at - interval '91 days' WHERE organization_id = $1", w.ID)
	assert.Equal(t, object{"approved_count": 0.0}, summary(w.Finance.person)["requisitions"].(object)["approval_time"], "only the last 90 days")
}

func TestSpendReport(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	order := w.issued(item{"10", 1_000, 0})
	w.receive(order, "4")
	w.authorized(order, "4")
	second := w.project("P2")
	h.must(201, w.finance("POST", "/budgets", object{"project_id": second, "cost_category_id": w.Category}))

	report := w.report(w.Finance.person, "/reports/spend")

	rows := report["rows"].([]any)
	require.Len(t, rows, 2)
	expected := amounts(1_000_000, 0, 6_000, 4_000)
	assert.Equal(t, expected, report["total"])
	for key, value := range map[string]any{
		"budget_id": w.Budget, "project_id": w.Project, "project_code": "P1", "project_name": "Project P1",
		"cost_category_id": w.Category, "cost_category_name": "Electrical",
	} {
		expected[key] = value
	}
	assert.Equal(t, expected, rows[0])
	assert.Equal(t, amounts(0, 0, 0, 0), w.report(w.Finance.person, "/reports/spend?project_id="+second)["total"])
	assert.Len(t, w.report(w.Manager.person, "/reports/spend")["rows"], 1, "only their project")
	assert.Empty(t, w.report(w.Manager.person, "/reports/spend?project_id="+second)["rows"])
	for _, p := range []person{w.Buyer.person, w.Engineer.person, w.Admin} {
		assert.Equal(t, 403, w.call(p, "GET", "/reports/spend", nil).Status)
		assert.Equal(t, 403, w.call(p, "GET", "/reports/spend.csv", nil).Status)
	}
}

func TestOverdueReport(t *testing.T) {
	h := newHarness(t)
	w := h.works(1_000_000)
	waiting, _ := w.submitted(100)
	_, _ = w.submitted(100) // not late
	unordered := w.approved(100)
	issued := w.issued(item{"10", 100, 0})
	pending, _ := w.orderAt("PENDING_APPROVAL", 100, 100)
	h.rewrite(t, `UPDATE approval_tasks t SET created_at = now() - interval '5 days' FROM workflow_instances i
		WHERE i.id = t.workflow_instance_id AND t.state = 'PENDING' AND (i.requisition_id = $1 OR i.purchase_order_id = $2)`, waiting, pending)
	h.rewrite(t, "UPDATE requisitions SET required_date = (now() AT TIME ZONE 'Asia/Dubai')::date - 2 WHERE id = $1", unordered)
	h.rewrite(t, "UPDATE purchase_orders SET delivery_date = (now() AT TIME ZONE 'Asia/Dubai')::date - 1 WHERE id = $1", issued)
	section := func(p person, name string) map[string]float64 {
		found, ok := w.report(p, "/reports/overdue")[name].(object)
		if !ok {
			return nil
		}
		late := map[string]float64{}
		for _, item := range found["items"].([]any) {
			late[item.(object)["subject_id"].(string)] = item.(object)["days_late"].(float64)
		}
		assert.EqualValues(t, len(late), found["total"])
		return late
	}

	assert.Equal(t, map[string]float64{waiting: 3, pending: 3}, section(w.Finance.person, "approvals"))
	assert.Equal(t, map[string]float64{unordered: 2}, section(w.Finance.person, "requests"))
	assert.Equal(t, map[string]float64{issued: 1}, section(w.Finance.person, "deliveries"))
	assert.Equal(t, map[string]float64{waiting: 3}, section(w.Engineer.person, "approvals"), "requesters see their own requisitions")
	assert.Nil(t, section(w.Engineer.person, "deliveries"))
	assert.Equal(t, map[string]float64{pending: 3}, section(w.Receiver.person, "approvals"))
	assert.Nil(t, section(w.Receiver.person, "requests"))
	assert.Empty(t, w.report(w.Admin, "/reports/overdue"))
	assert.Equal(t, 1.0, w.report(w.Buyer.person, "/dashboard/summary")["purchase_orders"].(object)["late_delivery_count"])
	assert.Equal(t, 1.0, w.report(w.Buyer.person, "/dashboard/summary")["requisitions"].(object)["late_count"])

	w.receive(issued, "10")
	assert.Empty(t, section(w.Finance.person, "deliveries"), "delivered")
	w.assign(w.Engineer)
	assert.Empty(t, section(w.Manager.person, "approvals"), "no longer their project")
	assert.Equal(t, 403, w.call(w.Admin, "GET", "/reports/overdue.csv", nil).Status)
	file := csvRows(t, h.must(200, w.call(w.Finance.person, "GET", "/reports/overdue.csv", nil)))
	require.Len(t, file, 4)
	assert.Equal(t, []string{"Late", "Requisition", "Purchase order", "Project code", "Due date", "Days late"}, file[0])
	assert.Equal(t, []string{"P1", time.Now().Add(4*time.Hour).UTC().AddDate(0, 0, -2).Format(time.DateOnly), "2"}, file[3][3:])
}

func csvRows(t *testing.T, r response) [][]string {
	t.Helper()
	assert.Equal(t, "text/csv", r.Header.Get("Content-Type"))
	assert.Regexp(t, `^attachment; filename="bureauflow-\w+\.csv"$`, r.Header.Get("Content-Disposition"))
	text, marked := strings.CutPrefix(r.Raw, "\ufeff")
	assert.True(t, marked, "spreadsheets need the mark to read UTF-8")
	rows, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	require.NoError(t, err)
	return rows
}

// N14, T23: a name that looks like a formula must stay text in a spreadsheet.
func TestSpreadsheetsDoNotRunExportedText(t *testing.T) {
	h := newHarness(t)
	o := h.office(123_456)
	category := func(name string) {
		id := h.must(201, o.call(o.Admin, "POST", "/cost-categories", object{"name": name})).id()
		h.must(201, o.call(o.Finance.person, "POST", "/budgets", object{"project_id": o.Project, "cost_category_id": id}))
	}
	names := []string{`=HYPERLINK("http://evil.test","x")`, "+1", "-1", "@SUM(1)", "كهرباء", `Wires, "thick"`}
	for _, name := range names {
		category(name)
	}
	h.rewrite(t, "UPDATE projects SET name = E'\\t=1+1' WHERE id = $1", o.Project)

	file := csvRows(t, h.must(200, o.call(o.Finance.person, "GET", "/reports/spend.csv", nil)))

	exported := map[string][]string{}
	for _, row := range file[1:] {
		exported[row[2]] = row
		assert.Equal(t, "'\t=1+1", row[1])
	}
	for i, name := range names {
		if i < 4 {
			name = "'" + name
		}
		assert.Contains(t, exported, name)
	}
	assert.Equal(t, []string{"1234.56", "0.00", "0.00", "0.00", "1234.56"}, exported["Electrical"][3:])
	taken := h.count("audit_logs", `organization_id = $1 AND action = 'report.export' AND after ->> 'report' = 'spend' AND after ->> 'rows' = '7'`, o.ID)
	assert.Equal(t, 1, taken, "every download is recorded")
	assert.Equal(t, 403, o.call(o.Engineer.person, "GET", "/reports/spend.csv", nil).Status)
	assert.Equal(t, 1, h.count("audit_logs", "organization_id = $1 AND action = 'report.export'", o.ID))
}

func TestReportsHaveASizeLimit(t *testing.T) {
	h := newHarness(t)
	o := h.office(0)
	add := func(from, to int) {
		h.rewrite(t, `WITH c AS (INSERT INTO cost_categories (id, organization_id, name)
			SELECT uuidv7(), $1, 'C' || i FROM generate_series($3::int, $4::int) i RETURNING id)
			INSERT INTO budgets (id, organization_id, project_id, cost_category_id) SELECT uuidv7(), $1, $2, id FROM c`, o.ID, o.Project, from, to)
		// PostgreSQL does this by itself within about a minute. Until then it may plan for the
		// few rows it knew, which takes seconds instead of milliseconds.
		h.exec(t, "ANALYZE cost_categories, budgets, projects")
	}
	add(2, 10_000)
	assert.Len(t, o.report(o.Finance.person, "/reports/spend")["rows"], 10_000)
	assert.Len(t, csvRows(t, h.must(200, o.call(o.Finance.person, "GET", "/reports/spend.csv", nil))), 10_001)
	add(10_001, 10_001)
	for _, path := range []string{"/reports/spend", "/reports/spend.csv"} {
		tooLarge := o.call(o.Finance.person, "GET", path, nil)
		assert.Equal(t, 422, tooLarge.Status)
		assert.Equal(t, "report_too_large", tooLarge.code())
	}
	assert.Empty(t, o.report(o.Finance.person, "/reports/spend?project_id="+o.project("P2"))["rows"])
}

// A slow report gives up instead of holding a connection.
func TestReportsHaveATimeLimit(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.exec(t, "ALTER ROLE bf_app SET lock_timeout = 0") // otherwise that limit could come first
	t.Cleanup(func() { h.exec(t, "ALTER ROLE bf_app SET lock_timeout = '5s'") })
	o := newHarness(t).office(0)
	tx, err := h.admin.Begin(ctx)
	require.NoError(t, err)
	defer func() { require.NoError(t, tx.Rollback(ctx)) }()
	_, err = tx.Exec(ctx, "LOCK TABLE budgets IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)

	start := time.Now()
	slow := o.call(o.Finance.person, "GET", "/reports/spend", nil)
	assert.Less(t, time.Since(start), 9*time.Second, "sooner than other requests, which get ten seconds")

	assert.Equal(t, 503, slow.Status, slow.Raw)
	assert.Equal(t, "temporarily_unavailable", slow.code())
}
