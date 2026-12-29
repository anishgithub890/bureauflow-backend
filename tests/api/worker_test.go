package api_test

// Shared steps for tests about what the worker does after a request.

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"bureauflow/internal/notification"
	"bureauflow/internal/platform/background"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/mail"
	eventqueue "bureauflow/internal/platform/outbox"
	"bureauflow/tests/dbtest"
)

// worker runs the background program step by step, with its own database role.
type worker struct {
	h     *harness
	db    *database.DB
	inbox *outbox // the emails that arrived
}

func (h *harness) worker() worker {
	h.t.Helper()
	db, err := database.Open(context.Background(), dbtest.Start(h.t).Worker, 6)
	require.NoError(h.t, err)
	h.t.Cleanup(db.Close)
	return worker{h: h, db: db, inbox: &outbox{}}
}

func (w worker) processWith(handler eventqueue.Handler) {
	w.h.t.Helper()
	events := eventqueue.NewWorker(w.db, slog.New(slog.DiscardHandler), handler, time.Second, time.Minute)
	require.NoError(w.h.t, background.Drain(context.Background(), events.ProcessNext))
}

// process handles all waiting events.
func (w worker) process() {
	w.h.t.Helper()
	w.processWith(notification.Handle)
}

// skipEvents forgets what happened so far, so that a test sees only what follows.
func (w worker) skipEvents() {
	w.h.t.Helper()
	w.h.exec(w.h.t, "UPDATE outbox_events SET state = 'PROCESSED', processed_at = now() WHERE state = 'PENDING'")
	w.h.exec(w.h.t, "UPDATE email_deliveries SET state = 'SKIPPED' WHERE state = 'PENDING'")
}

func (w worker) sendEmails() {
	w.h.t.Helper()
	sender := notification.NewEmailSender(w.db, w.inbox, slog.New(slog.DiscardHandler), "https://app.test", time.Minute)
	require.NoError(w.h.t, background.Drain(context.Background(), sender.SendNext))
}

func (w worker) emailsTo(p person) (emails []mail.Message) {
	w.inbox.mu.Lock()
	defer w.inbox.mu.Unlock()
	for _, m := range w.inbox.sent {
		if m.To == p.Email {
			emails = append(emails, m)
		}
	}
	return emails
}

// remind acts as if it were this hour of today in Dubai.
func (w worker) remind(hour, minute int) {
	w.h.t.Helper()
	dubai, err := time.LoadLocation("Asia/Dubai")
	require.NoError(w.h.t, err)
	now := time.Now().In(dubai)
	at := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, dubai)
	require.NoError(w.h.t, notification.Remind(context.Background(), w.db, at))
}

func (c company) notifications(p person) []object {
	c.h.t.Helper()
	return c.h.must(200, c.call(p, "GET", "/notifications?limit=100", nil)).list()
}

// kinds lists what a person was told, oldest first.
func (c company) kinds(p person) []string {
	c.h.t.Helper()
	list := c.notifications(p)
	kinds := make([]string, len(list))
	for i, n := range list {
		kinds[len(list)-1-i] = n["kind"].(string)
	}
	return kinds
}

// rewrite changes stored rows in ways the guards forbid, to make documents look old.
func (h *harness) rewrite(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, pgx.BeginFunc(ctx, h.admin, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL session_replication_role = replica"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, sql, args...)
		return err
	}))
}
