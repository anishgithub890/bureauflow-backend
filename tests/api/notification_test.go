package api_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/notification"
	"bureauflow/internal/platform/mail"
	eventqueue "bureauflow/internal/platform/outbox"
	"bureauflow/tests/dbtest"
)

var subjectPaths = map[string]string{"REQUISITION": "/requisitions/", "PURCHASE_ORDER": "/purchase-orders/", "INVOICE": "/invoices/"}

// FR15, FR16: from the budget to the payment, the right people hear about each step once,
// and can open what they are told about.
func TestNotificationsReachTheRightPeople(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	w := h.works(9_000_000)
	worker.skipEvents()
	auditor := w.join(h.person("auditor"), "auditor")

	// The worker runs between the steps, as it does in real life.
	budgetChange := w.propose(1_000)
	worker.process()
	h.must(200, w.call(w.Finance2.person, "POST", "/budget-adjustments/"+budgetChange+"/approve", nil))
	requisition, task := w.submitted(123_456)
	worker.process()
	h.must(200, w.decide(w.Manager.person, task, "approve"))
	worker.process()
	order := h.must(201, w.order(w.selected(requisition, 123_456))).id()
	submitted := h.must(200, w.submitOrder(order))
	worker.process()
	h.must(200, w.decide(w.Finance.person, lastTask(submitted), "approve"))
	worker.process()
	h.must(200, w.issue(order))
	w.receive(order, "1")
	wrong := w.billBody(order, "1")
	wrong["lines"].([]object)[0]["unit_price_minor"] = 123_457
	mistaken := h.must(201, w.enter(wrong)).id()
	h.must(200, w.finance("POST", "/invoices/"+mistaken+"/match", nil))
	h.must(200, w.voidInvoice(mistaken))
	w.authorized(order, "1")
	worker.process()
	worker.sendEmails()

	for name, expected := range map[string]struct {
		who   person
		kinds []string
	}{
		"requester":         {w.Engineer.person, []string{"APPROVED", "ORDER_PLACED", "GOODS_RECEIVED"}},
		"project manager":   {w.Manager.person, []string{"APPROVAL_NEEDED"}},
		"buyer":             {w.Buyer.person, []string{"READY_TO_ORDER", "APPROVED", "GOODS_RECEIVED"}},
		"finance":           {w.Finance.person, []string{"BUDGET_CHANGE_APPROVED", "APPROVAL_NEEDED"}},
		"second finance":    {w.Finance2.person, []string{"BUDGET_CHANGE_PROPOSED", "APPROVAL_NEEDED"}},
		"receiver":          {w.Receiver.person, []string{"ORDER_ISSUED"}},
		"payer":             {w.Payer.person, []string{"INVOICE_EXCEPTION", "INVOICE_AUTHORIZED"}},
		"admin":             {w.Admin, []string{}},
		"auditor, who sees": {auditor.person, []string{}},
	} {
		assert.Equal(t, expected.kinds, w.kinds(expected.who), name)
		emails := worker.emailsTo(expected.who)
		require.Len(t, emails, len(expected.kinds), name)
		for i, n := range w.notifications(expected.who) {
			subject := n["subject_id"].(string)
			if path, ok := subjectPaths[n["subject_type"].(string)]; ok {
				assert.Equal(t, 200, w.call(expected.who, "GET", path+subject, nil).Status, "%s cannot open: %s", name, n["title"])
			} else {
				assert.Equal(t, w.Budget, subject)
			}
			email := emails[len(emails)-1-i]
			assert.Equal(t, n["title"], email.Subject)
			assert.Contains(t, email.Text, "https://app.test/o/")
			assert.Contains(t, email.Text, subject)
			for _, amount := range []string{"123456", "1,234", "1234.56", "AED"} {
				assert.NotContains(t, email.Text+email.Subject, amount, "emails never contain amounts")
			}
		}
	}
	titles := w.notifications(w.Buyer.person)
	assert.Regexp(t, `^Requisition PR-\d{4}-000001 is approved and ready to order$`, titles[2]["title"])
	assert.Regexp(t, `^Purchase order for PR-\d{4}-000001 was approved$`, w.notifications(w.Buyer.person)[1]["title"], "it has no number yet")
	assert.Regexp(t, `^Purchase order PO-\d{4}-000001: goods were received$`, titles[0]["title"])
}

func TestNotificationsAboutRejections(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	s := h.shop(100_000)
	_, task := s.submitted(1_000)
	h.must(200, s.decide(s.Manager.person, task, "reject"))
	_, requisition := s.orderAt("PENDING_APPROVAL", 1_000, 900)
	order := h.must(200, s.buy("GET", "/purchase-orders?requisition_id="+requisition, nil)).list()[0]["id"].(string)
	h.must(200, s.decide(s.Finance2.person, lastTask(h.must(200, s.buy("GET", "/purchase-orders/"+order, nil))), "reject"))
	h.must(200, s.call(s.Finance2.person, "POST", "/budget-adjustments/"+s.propose(500)+"/reject", object{"reason": "no"}))

	worker.process()

	assert.Equal(t, []string{"REJECTED", "APPROVED"}, s.kinds(s.Engineer.person))
	assert.Equal(t, []string{"READY_TO_ORDER", "REJECTED"}, s.kinds(s.Buyer.person))
	assert.Equal(t, []string{"BUDGET_CHANGE_APPROVED", "BUDGET_CHANGE_REJECTED"}, s.kinds(s.Finance.person))
	assert.Empty(t, s.kinds(s.Finance2.person), "everything was decided when the worker ran")
	for _, n := range s.notifications(s.Finance.person) {
		assert.NotContains(t, n["title"], "500")
	}
}

// Done when: each event notifies each person once, also after a crash.
func TestNotificationsAppearOnceDespiteCrashes(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	w := h.works(100_000)
	w.receive(w.issued(item{"10", 100, 0}), "10")
	stored := func() int { return h.count("notifications", "organization_id = $1", w.ID) }
	waiting := h.count("outbox_events", "organization_id = $1 AND state = 'PENDING'", w.ID)
	require.Positive(t, waiting)

	worker.processWith(func(ctx context.Context, tx pgx.Tx, event eventqueue.Delivery) error {
		require.NoError(t, notification.Handle(ctx, tx, event))
		return errors.New("crash after the work, before the commit")
	})
	assert.Zero(t, stored(), "a crash leaves nothing behind")

	h.exec(t, "UPDATE outbox_events SET available_at = now() WHERE state = 'PENDING'")
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(worker.process)
	}
	workers.Wait()
	first := stored()
	assert.Equal(t, 8, first)
	assert.Zero(t, h.count("outbox_events", "organization_id = $1 AND state <> 'PROCESSED'", w.ID))

	h.exec(t, "UPDATE outbox_events SET state = 'PENDING', available_at = now()")
	worker.process()
	assert.Equal(t, first, stored(), "processing everything again tells nobody twice")
	assert.Equal(t, first, h.count("email_deliveries", "organization_id = $1", w.ID))
}

func (o office) twoSteps() {
	o.h.t.Helper()
	policies := o.h.must(200, o.call(o.Admin, "GET", "/workflows", nil)).list()
	o.h.must(201, o.call(o.Admin, "POST", "/workflows/"+policies[1]["id"].(string)+"/versions", object{"steps": []object{
		{"name": "Project", "role": "project_manager"}, {"name": "Finance", "role": "finance_approver"},
	}}))
}

func TestNotificationsFollowTheApprovalSteps(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	o := h.office(100_000)
	o.twoSteps()
	worker.process()
	before := len(o.kinds(o.Finance2.person))

	id, task := o.submitted(100)
	worker.process()
	assert.Equal(t, []string{"APPROVAL_NEEDED"}, o.kinds(o.Manager.person))
	assert.Len(t, o.kinds(o.Finance2.person), before, "not their turn yet")
	h.must(200, o.decide(o.Manager.person, task, "approve"))
	worker.process()
	assert.Len(t, o.kinds(o.Finance2.person), before+1)
	assert.Empty(t, o.kinds(o.Engineer.person), "not decided yet")
	approvals := o.requisition(id)["approvals"].([]any)
	h.must(200, o.decide(o.Finance.person, approvals[1].(object)["id"].(string), "approve"))
	worker.process()
	assert.Equal(t, []string{"APPROVED"}, o.kinds(o.Engineer.person))

	// The same while the worker is behind: nobody is asked for a decision that is made.
	id, task = o.submitted(200)
	h.must(200, o.decide(o.Manager.person, task, "approve"))
	worker.process()
	assert.Equal(t, []string{"APPROVAL_NEEDED"}, o.kinds(o.Manager.person), "already decided")
	assert.Len(t, o.kinds(o.Finance2.person), before+2, "two events led to the same task")
	h.must(200, o.call(o.Engineer.person, "POST", "/requisitions/"+id+"/cancel", object{"reason": "x"}))
}

// Recipients are decided when the event is processed, not when it happened.
func TestNotificationsOnlyForThoseWhoMayRead(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	s := h.shop(100_000)
	worker.process()
	worker.sendEmails()
	other := s.join(h.person("other"), "project_manager")
	h.redis.FlushAll() // allow more invitations
	leaver := s.join(h.person("leaver"), "requester")
	s.assign(s.Engineer, s.Manager, other, leaver)
	theirs := s.draft(leaver.person, 300)
	h.must(200, s.decide(other.person, lastTask(h.must(200, s.submit(leaver.person, theirs))), "approve"))
	_, _ = s.submitted(100)
	_, decided := s.submitted(200)
	h.must(200, s.decide(other.person, decided, "approve"))

	s.assign(s.Engineer, other) // the manager leaves the project before the worker runs
	for _, gone := range []member{s.Buyer, leaver} {
		h.must(200, s.call(s.Admin, "POST", "/members/"+gone.ID+"/revoke", nil))
	}
	worker.process()
	h.must(200, s.call(s.Admin, "POST", "/members/"+s.Engineer.ID+"/revoke", nil)) // before the email
	worker.sendEmails()

	assert.Empty(t, s.kinds(s.Manager.person))
	assert.Equal(t, []string{"APPROVAL_NEEDED"}, s.kinds(other.person))
	for _, gone := range []member{s.Buyer, leaver} {
		assert.Zero(t, h.count("notifications n JOIN users u ON u.id = n.recipient_id", "u.email = $1", gone.Email))
	}
	assert.Equal(t, 1, h.count("notifications n JOIN users u ON u.id = n.recipient_id", "u.email = $1", s.Engineer.Email))
	assert.Empty(t, worker.emailsTo(s.Engineer.person), "no email to someone who has left")
	assert.Equal(t, 1, h.count("email_deliveries", "organization_id = $1 AND state = 'SKIPPED'", s.ID))
}

// N14: a member's notifications are invisible to everyone else, colleagues included.
func TestNotificationsArePrivate(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(100_000)
	o.submitted(100)
	worker.process()
	own := o.notifications(o.Manager.person)
	require.Len(t, own, 1)
	id := own[0]["id"].(string)
	read := func(p person) response { return o.call(p, "POST", "/notifications/"+id+"/read", nil) }

	assert.Equal(t, 404, read(o.Engineer.person).Status)
	assert.Equal(t, 404, read(o.Admin).Status)
	h.must(200, o.call(o.Admin, "POST", "/notifications/read-all", nil))
	assert.NotContains(t, o.notifications(o.Manager.person)[0], "read_at")
	assert.Equal(t, 200, read(o.Manager.person).Status)

	// The database hides them on its own.
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbtest.Start(t).App)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(ctx)) }()
	visible := func(email string) (count int) {
		require.NoError(t, pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('app.org_id', $1, true), set_config('app.user_id', $2, true)", o.ID, h.userID(email)); err != nil {
				return err
			}
			return tx.QueryRow(ctx, "SELECT count(*) FROM notifications").Scan(&count)
		}))
		return count
	}
	assert.Equal(t, 1, visible(o.Manager.Email))
	assert.Equal(t, 1, visible(o.Finance.Email), "only their own, about the budget")
	assert.Zero(t, visible(o.Admin.Email))
}

func (h *harness) userID(email string) (id string) {
	h.t.Helper()
	require.NoError(h.t, h.admin.QueryRow(context.Background(), "SELECT id::text FROM users WHERE email = $1", email).Scan(&id))
	return id
}

// slowMailer lets something else happen while an email is on its way.
type slowMailer struct{ meanwhile func() }

func (m slowMailer) Send(context.Context, mail.Message) error {
	m.meanwhile()
	return nil
}

func TestAnEmailBeingSentIsNotTakenTwice(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	o := h.office(0)
	o.submittedWithoutBudget(t)
	worker.process()
	logger := slog.New(slog.DiscardHandler)
	other := notification.NewEmailSender(worker.db, worker.inbox, logger, "https://app.test", time.Minute)
	sender := notification.NewEmailSender(worker.db, slowMailer{func() {
		found, err := other.SendNext(context.Background())
		assert.NoError(t, err)
		assert.False(t, found, "it is hidden from other workers")
	}}, logger, "https://app.test", time.Minute)

	found, err := sender.SendNext(context.Background())

	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, 1, h.count("email_deliveries", "organization_id = $1 AND state = 'SENT'", o.ID))
}

func TestReadingNotifications(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	o := h.office(100_000)
	for range 3 {
		o.submitted(100)
	}
	worker.process()
	get := func(query string) response {
		return h.must(200, o.call(o.Manager.person, "GET", "/notifications"+query, nil))
	}
	unread := func() any { return get("").Body["meta"].(object)["unread_count"] }

	page := get("?limit=2")
	require.Len(t, page.list(), 2)
	rest := get("?limit=2&cursor=" + page.Body["meta"].(object)["next_cursor"].(string))
	require.Len(t, rest.list(), 1)
	assert.Nil(t, rest.Body["meta"].(object)["next_cursor"])
	assert.EqualValues(t, 3, unread())

	id := rest.list()[0]["id"].(string)
	first := h.must(200, o.call(o.Manager.person, "POST", "/notifications/"+id+"/read", nil)).data()
	again := h.must(200, o.call(o.Manager.person, "POST", "/notifications/"+id+"/read", nil)).data()
	assert.Equal(t, first["read_at"], again["read_at"])
	assert.EqualValues(t, 2, unread())
	assert.Len(t, get("?unread=true").list(), 2)
	all := h.must(200, o.call(o.Manager.person, "POST", "/notifications/read-all", nil))
	assert.EqualValues(t, 2, all.data()["read_count"])
	assert.EqualValues(t, 0, unread())
	assert.Empty(t, get("?unread=true").list())
	assert.Len(t, get("").list(), 3)
}

func TestNotificationEmailsAreRetried(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	worker.skipEvents()
	o := h.office(0)
	o.submittedWithoutBudget(t)
	worker.process()
	state := func(state string, attempts int) int {
		return h.count("email_deliveries", "organization_id = $1 AND state = $2 AND attempts = $3", o.ID, state, attempts)
	}
	becomes := func(attempts int) {
		h.rewrite(t, `UPDATE email_deliveries SET state = 'PENDING', attempts = $1, available_at = now(), lease_token = NULL
			WHERE organization_id = $2`, attempts, o.ID)
	}
	tries := func() int { return len(worker.emailsTo(o.Manager.person)) }

	worker.inbox.broken = true
	worker.sendEmails()
	require.Equal(t, 1, state("PENDING", 1))
	assert.Equal(t, 1, tries())
	assert.Len(t, o.notifications(o.Manager.person), 1, "the app shows it even while email is down")
	worker.sendEmails()
	assert.Equal(t, 1, tries(), "it waits before the next try")
	becomes(9)
	worker.sendEmails()
	require.Equal(t, 1, state("DEAD", 10))
	becomes(10)
	worker.sendEmails()
	require.Equal(t, 1, state("DEAD", 11), "a message that keeps crashing the worker is not tried again")
	assert.Equal(t, 2, tries())

	worker.inbox.broken = false
	becomes(1)
	var senders sync.WaitGroup
	for range 4 {
		senders.Go(worker.sendEmails)
	}
	senders.Wait()
	assert.Equal(t, 1, state("SENT", 2))
	assert.Equal(t, 3, tries(), "several workers send it once")
}

// submittedWithoutBudget gives the manager one notification.
func (o office) submittedWithoutBudget(t *testing.T) {
	t.Helper()
	o.allocate(1_000)
	o.h.exec(t, "UPDATE outbox_events SET state = 'PROCESSED', processed_at = now() WHERE state = 'PENDING'")
	o.submitted(100)
}

func TestReminders(t *testing.T) {
	h := newHarness(t)
	worker := h.worker()
	s := h.shop(100_000)
	late, _ := s.submitted(100)
	fresh, _ := s.submitted(100)
	unordered := s.approved(100)
	issued, _ := s.orderAt("ISSUED", 100, 100)
	pending, _ := s.orderAt("PENDING_APPROVAL", 100, 100)
	worker.skipEvents()
	age := func(days int) {
		h.rewrite(t, `UPDATE approval_tasks t SET created_at = now() - make_interval(days => $1 + 2) FROM workflow_instances i
			WHERE i.id = t.workflow_instance_id AND t.state = 'PENDING' AND (i.requisition_id = $2 OR i.purchase_order_id = $3)`, days, late, pending)
		h.rewrite(t, "UPDATE requisitions SET required_date = (now() AT TIME ZONE 'Asia/Dubai')::date - $1::int WHERE id = $2", days, unordered)
		h.rewrite(t, "UPDATE purchase_orders SET delivery_date = (now() AT TIME ZONE 'Asia/Dubai')::date - $1::int WHERE id = $2", days, issued)
	}
	told := func(p person) (subjects []string) {
		for _, n := range s.notifications(p) {
			subjects = append(subjects, n["kind"].(string)+" "+n["subject_id"].(string))
		}
		slices.Sort(subjects)
		return subjects
	}

	age(0)
	worker.remind(9, 0)
	assert.Empty(t, told(s.Buyer.person), "the last day is not late")
	age(1)
	worker.remind(7, 59)
	assert.Empty(t, told(s.Buyer.person), "not before eight in the morning")
	worker.remind(8, 0)
	worker.remind(8, 15)

	assert.Equal(t, []string{"APPROVAL_OVERDUE " + late}, told(s.Manager.person))
	assert.NotContains(t, strings.Join(told(s.Manager.person), " "), fresh)
	assert.Equal(t, []string{"DELIVERY_OVERDUE " + issued, "REQUEST_OVERDUE " + unordered}, told(s.Buyer.person))
	assert.Equal(t, []string{"APPROVAL_OVERDUE " + pending}, told(s.Finance.person))
	assert.Empty(t, told(s.Engineer.person))
	age(7)
	worker.remind(8, 0)
	assert.Len(t, told(s.Buyer.person), 2, "one reminder a week")
	age(8)
	worker.remind(8, 0)
	assert.Len(t, told(s.Buyer.person), 4, "the next week")
	h.rewrite(t, "UPDATE organizations SET status = 'SUSPENDED' WHERE id = $1", s.ID)
	age(15)
	worker.remind(8, 0)
	assert.Equal(t, 10, h.count("notifications", "organization_id = $1", s.ID), "a suspended organization hears nothing")
	h.rewrite(t, "UPDATE organizations SET status = 'ACTIVE' WHERE id = $1", s.ID)
	worker.sendEmails()
	assert.Len(t, worker.emailsTo(s.Buyer.person), 4)
}

// The rule for reading in SQL, which the worker uses, must agree with the API.
func TestWorkerAndAPIAgreeOnWhoMayRead(t *testing.T) {
	h := newHarness(t)
	w := h.works(100_000)
	h.redis.FlushAll()                                          // allow more invitations
	outsider := w.join(h.person("outsider"), "project_manager") // in no project
	both := w.join(h.person("both"), "requester", "receiver")   // sees own requisitions only, as nobody assigned them
	auditor := w.join(h.person("auditor"), "auditor")
	admin := member{person: w.Admin, ID: w.memberID(w.Admin.Email)}
	order := w.issued(item{"10", 100, 0})
	requisition := w.orderData(order)["requisition_id"].(string)
	invoice := h.must(201, func() response { w.receive(order, "10"); return w.enter(w.billBody(order, "10")) }()).id()
	owner := w.requisition(requisition)["requester"].(object)["id"]
	seen := 0

	for name, m := range map[string]member{
		"requester": w.Engineer, "manager": w.Manager, "finance": w.Finance, "buyer": w.Buyer, "receiver": w.Receiver,
		"payer": w.Payer, "outsider": outsider, "both": both, "auditor": auditor, "admin": admin,
	} {
		for permission, document := range map[string]string{
			"requisition.read": "/requisitions/" + requisition, "po.read": "/purchase-orders/" + order, "invoice.read": "/invoices/" + invoice,
		} {
			var may bool
			ownedBy := any(nil)
			if permission == "requisition.read" {
				ownedBy = owner
			}
			ctx := context.Background()
			require.NoError(t, pgx.BeginFunc(ctx, h.admin, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('app.org_id', $1, true)", w.ID); err != nil {
					return err
				}
				return tx.QueryRow(ctx, "SELECT app.member_can($1, $2, $3, $4)", m.ID, permission, w.Project, ownedBy).Scan(&may)
			}))
			status := w.call(m.person, "GET", document, nil).Status
			assert.Equal(t, status == 200, may, "%s, %s: the API answers %d", name, permission, status)
			if may {
				seen++
			}
		}
	}
	assert.Greater(t, seen, 10)
}

// The worker writes emails, so the database does not let it see money at all.
func TestWorkerCannotReadAmounts(t *testing.T) {
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbtest.Start(t).Worker)
	require.NoError(t, err)
	defer func() { require.NoError(t, conn.Close(ctx)) }()

	for _, sql := range []string{
		"SELECT gross_minor FROM requisitions", "SELECT justification FROM requisitions", "SELECT gross_minor FROM purchase_orders",
		"SELECT gross_minor FROM invoices", "SELECT allocated_minor FROM budgets", "SELECT amount_minor FROM budget_adjustments",
		"SELECT 1 FROM payment_records", "SELECT 1 FROM comments", "UPDATE requisitions SET state = 'APPROVED'",
		"UPDATE notifications SET title = 'x'", "DELETE FROM notifications",
	} {
		_, err := conn.Exec(ctx, sql)
		assert.ErrorContains(t, err, "permission denied", sql)
	}
}
