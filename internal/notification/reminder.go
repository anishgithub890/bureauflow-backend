package notification

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/notification/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/database"
)

// reminderHour is when reminders start each day, in the organization's time zone.
const reminderHour = 8

// The rules of the overdue_items view.
const (
	ruleApproval = "APPROVAL"
	ruleRequest  = "REQUEST"
	ruleDelivery = "DELIVERY"
)

// Remind tells people about late documents they can do something about. Each document gives
// one reminder per rule and week of being late, so running this often repeats nothing.
func Remind(ctx context.Context, db *database.DB, now time.Time) error {
	var organizations []uuid.UUID
	err := db.InAnonymousTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		organizations, err = store.New(tx).OrganizationsAwake(ctx, store.OrganizationsAwakeParams{At: now, FromHour: reminderHour})
		return err
	})
	if err != nil {
		return fmt.Errorf("list organizations: %w", err)
	}
	var failures []error
	for _, id := range organizations {
		// A problem in one organization must not silence the others.
		if err := db.InSystemTx(ctx, id, func(ctx context.Context, tx pgx.Tx) error { return remind(ctx, tx, id) }); err != nil {
			failures = append(failures, fmt.Errorf("remind organization %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

func remind(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID) error {
	queries := store.New(tx)
	items, err := queries.ItemsToRemind(ctx, organizationID)
	if err != nil {
		return fmt.Errorf("find late documents: %w", err)
	}
	for _, item := range items {
		n, err := reminder(item)
		if err != nil {
			return err
		}
		if err := send(ctx, queries, organizationID, nil, n); err != nil {
			return err
		}
	}
	return nil
}

func reminder(item store.ItemsToRemindRow) (notice, error) {
	about := requisitionDocument(item.SubjectID, item.ProjectID, item.RequesterID, item.RequisitionNumber)
	if item.SubjectType == string(openapi.NotificationSubjectPURCHASEORDER) {
		about = orderDocument(item.SubjectID, item.ProjectID, item.OrderNumber, item.RequisitionNumber)
	}
	n := notice{About: about, Key: item.DedupeKey}
	switch item.Rule {
	case ruleApproval:
		n.Kind, n.To = openapi.NotificationKindAPPROVALOVERDUE, audience{Task: &item.ItemID, Holding: authorization.ApprovalDecide}
	case ruleRequest:
		n.Kind, n.To = openapi.NotificationKindREQUESTOVERDUE, audience{Holding: authorization.POManage}
	case ruleDelivery:
		n.Kind, n.To = openapi.NotificationKindDELIVERYOVERDUE, audience{Holding: authorization.POManage}
	default:
		return notice{}, fmt.Errorf("no reminder for rule %q", item.Rule)
	}
	return n, nil
}
