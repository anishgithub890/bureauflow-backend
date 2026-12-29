package notification

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/identity"
	"bureauflow/internal/notification/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/pagination"
)

// Handler shows members their own notifications. Row-level security hides those of others.
type Handler struct{ guard *authorization.Guard }

// NewHandler returns a Handler.
func NewHandler(guard *authorization.Guard) *Handler { return &Handler{guard: guard} }

// ListNotifications implements openapi.StrictServerInterface.
func (h *Handler) ListNotifications(ctx context.Context, r openapi.ListNotificationsRequestObject) (openapi.ListNotificationsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	response := openapi.ListNotifications200JSONResponse{}
	err = h.guard.DoAsMember(ctx, principal.Scope(r.Params.XOrganizationId), func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		queries := store.New(tx)
		rows, err := queries.ListNotifications(ctx, store.ListNotificationsParams{
			OrganizationID: actor.OrganizationID, RecipientID: actor.UserID, OnlyUnread: r.Params.Unread != nil && *r.Params.Unread,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list notifications: %w", err)
		}
		unread, err := queries.CountUnread(ctx, store.CountUnreadParams{OrganizationID: actor.OrganizationID, RecipientID: actor.UserID})
		if err != nil {
			return fmt.Errorf("count unread notifications: %w", err)
		}
		rows, next, err := pagination.Cut(page, rows, func(n store.ListNotificationsRow) (time.Time, uuid.UUID) { return n.CreatedAt, n.ID })
		response.Data = make([]openapi.Notification, len(rows))
		for i, row := range rows {
			response.Data[i] = toNotification(row)
		}
		response.Meta = openapi.NotificationMeta{NextCursor: next, UnreadCount: int(unread)}
		return err
	})
	if err != nil {
		return nil, err
	}
	return response, nil
}

// ReadNotification implements openapi.StrictServerInterface.
func (h *Handler) ReadNotification(ctx context.Context, r openapi.ReadNotificationRequestObject) (openapi.ReadNotificationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	var row store.MarkReadRow
	err = h.guard.DoAsMember(ctx, principal.Scope(r.Params.XOrganizationId), func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		row, err = store.New(tx).MarkRead(ctx, store.MarkReadParams{OrganizationID: actor.OrganizationID, RecipientID: actor.UserID, ID: r.Id})
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound()
		}
		if err != nil {
			return fmt.Errorf("mark notification as read: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return openapi.ReadNotification200JSONResponse{Data: toNotification(store.ListNotificationsRow(row))}, nil
}

// ReadAllNotifications implements openapi.StrictServerInterface.
func (h *Handler) ReadAllNotifications(ctx context.Context, r openapi.ReadAllNotificationsRequestObject) (openapi.ReadAllNotificationsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	var count int64
	err = h.guard.DoAsMember(ctx, principal.Scope(r.Params.XOrganizationId), func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		count, err = store.New(tx).MarkAllRead(ctx, store.MarkAllReadParams{OrganizationID: actor.OrganizationID, RecipientID: actor.UserID})
		if err != nil {
			return fmt.Errorf("mark all notifications as read: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return openapi.ReadAllNotifications200JSONResponse{Data: openapi.ReadAllResult{ReadCount: int(count)}}, nil
}

func toNotification(n store.ListNotificationsRow) openapi.Notification {
	return openapi.Notification{
		Id: n.ID, Kind: openapi.NotificationKind(n.Kind), Title: n.Title, ReadAt: n.ReadAt, CreatedAt: n.CreatedAt,
		SubjectType: openapi.NotificationSubject(n.SubjectType), SubjectId: n.SubjectID,
	}
}
