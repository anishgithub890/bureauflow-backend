package notification

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/notification/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/mail"
	"bureauflow/internal/platform/outbox"
)

const (
	emailPending = "PENDING"
	emailSent    = "SENT"
	emailSkipped = "SKIPPED"
	emailDead    = "DEAD"

	maxErrorLength = 500
)

// pages are where the web app shows each kind of document.
var pages = map[openapi.NotificationSubject]string{
	openapi.NotificationSubjectREQUISITION:   "requisitions",
	openapi.NotificationSubjectPURCHASEORDER: "purchase-orders",
	openapi.NotificationSubjectINVOICE:       "invoices",
	openapi.NotificationSubjectBUDGET:        "budgets",
}

// Mailer sends one email.
type Mailer interface {
	Send(ctx context.Context, message mail.Message) error
}

// EmailSender sends the queued emails. No transaction is open while it talks to the mail
// server. If it crashes between sending and recording that, the email is sent twice.
type EmailSender struct {
	db         *database.DB
	mailer     Mailer
	logger     *slog.Logger
	webBaseURL string
	lease      time.Duration
}

// NewEmailSender returns an EmailSender. Lease is how long one email may take before
// another worker may try it.
func NewEmailSender(db *database.DB, mailer Mailer, logger *slog.Logger, webBaseURL string, lease time.Duration) *EmailSender {
	return &EmailSender{db: db, mailer: mailer, logger: logger, webBaseURL: webBaseURL, lease: lease}
}

// SendNext handles one due email and reports whether there was one. An error means the
// outcome could not be stored; the email returns when its lease ends.
func (s *EmailSender) SendNext(ctx context.Context) (found bool, err error) {
	token := uuid.New()
	var email store.ClaimEmailRow
	err = s.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		email, err = store.New(tx).ClaimEmail(ctx, store.ClaimEmailParams{LeaseToken: token, LeaseSeconds: s.lease.Seconds()})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim email: %w", err)
	}
	if email.Attempts > outbox.MaxAttempts {
		return true, s.fail(ctx, email, token, errors.New("gave up after repeated crashes"))
	}
	// A normal shutdown lets the current email finish, so that it is not sent again later.
	ctx = context.WithoutCancel(ctx)
	state, err := s.deliver(ctx, email)
	if err != nil {
		return true, s.fail(ctx, email, token, err)
	}
	return true, s.finish(ctx, email, token, state)
}

func (s *EmailSender) deliver(ctx context.Context, email store.ClaimEmailRow) (state string, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.lease)
	defer cancel()
	var content store.EmailContentRow
	err = s.db.InSystemTx(ctx, email.OrganizationID, func(ctx context.Context, tx pgx.Tx) error {
		content, err = store.New(tx).EmailContent(ctx, store.EmailContentParams{OrganizationID: email.OrganizationID, ID: email.NotificationID})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return emailSkipped, nil
	}
	if err != nil {
		return "", fmt.Errorf("load email: %w", err)
	}
	message, err := s.compose(content)
	if err != nil {
		return "", err
	}
	return emailSent, s.mailer.Send(ctx, message)
}

func (s *EmailSender) compose(c store.EmailContentRow) (mail.Message, error) {
	page, ok := pages[openapi.NotificationSubject(c.SubjectType)]
	if !ok {
		return mail.Message{}, fmt.Errorf("no page for %q", c.SubjectType)
	}
	return mail.Message{
		To: c.Email, Subject: c.Title,
		Text: fmt.Sprintf("Hello %s,\n\n%s.\n\nOpen it in BureauFlow:\n%s/o/%s/%s/%s\n\nYou receive this email as a member of %s.\n",
			c.DisplayName, c.Title, s.webBaseURL, c.Slug, page, c.SubjectID, c.OrganizationName),
	}, nil
}

func (s *EmailSender) finish(ctx context.Context, email store.ClaimEmailRow, token uuid.UUID, state string) error {
	return s.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.New(tx).FinishEmail(ctx, store.FinishEmailParams{State: state, NotificationID: email.NotificationID, LeaseToken: token})
		if err != nil {
			return fmt.Errorf("record sent email: %w", err)
		}
		return nil
	})
}

func (s *EmailSender) fail(ctx context.Context, email store.ClaimEmailRow, token uuid.UUID, cause error) error {
	state, level := emailPending, slog.LevelWarn
	if email.Attempts >= outbox.MaxAttempts {
		state, level = emailDead, slog.LevelError
	}
	s.logger.Log(ctx, level, "email failed", "notification_id", email.NotificationID, "attempt", email.Attempts, "state", state, "error", cause)
	message := []rune(cause.Error())
	return s.db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.New(tx).FailEmail(ctx, store.FailEmailParams{
			State: state, LastError: string(message[:min(len(message), maxErrorLength)]),
			DelaySeconds: outbox.RetryDelay(int(email.Attempts)).Seconds(), NotificationID: email.NotificationID, LeaseToken: token,
		})
		if err != nil {
			return fmt.Errorf("record failed email: %w", err)
		}
		return nil
	})
}
