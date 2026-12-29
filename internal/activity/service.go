// Package activity shows what happened to a document: comments that people write, and a
// timeline of who did what. Whoever may read the document may see and add to it.
package activity

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/activity/store"
	"bureauflow/internal/authorization"
	"bureauflow/internal/invoice"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/purchaseorder"
	"bureauflow/internal/requisition"
)

// Document is what comments and a timeline belong to. Exactly one field is set.
type Document struct{ Requisition, PurchaseOrder, Invoice *uuid.UUID }

// Service implements the use cases of this module.
type Service struct {
	guard        *authorization.Guard
	requisitions requisition.Directory
	orders       purchaseorder.Directory
	invoices     invoice.Directory
}

// NewService returns a Service.
func NewService(guard *authorization.Guard) *Service { return &Service{guard: guard} }

// open runs work if the caller may read the document.
func (s *Service) open(ctx context.Context, scope database.Scope, document Document, work authorization.Work) error {
	permission := authorization.RequisitionRead
	switch {
	case document.PurchaseOrder != nil:
		permission = authorization.PORead
	case document.Invoice != nil:
		permission = authorization.InvoiceRead
	}
	return s.guard.Do(ctx, scope, permission, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		var err error
		switch assignedTo := actor.AssignedTo(permission); permission {
		case authorization.PORead:
			err = s.orders.RequireVisible(ctx, tx, scope.OrganizationID, *document.PurchaseOrder, assignedTo)
		case authorization.InvoiceRead:
			err = s.invoices.RequireVisible(ctx, tx, scope.OrganizationID, *document.Invoice, assignedTo)
		default:
			err = s.requisitions.RequireVisible(ctx, tx, actor, *document.Requisition)
		}
		if err != nil {
			return err
		}
		return work(ctx, tx, actor)
	})
}

// Comment adds a comment. Nobody can change or delete it afterwards.
func (s *Service) Comment(ctx context.Context, scope database.Scope, key string, document Document, body string) (comment openapi.Comment, err error) {
	body, err = apperr.RequiredText("body", body)
	if err != nil {
		return comment, err
	}
	request := idempotency.Request{Scope: scope, Operation: "comment.create", Key: key, Content: []any{document, body}}
	err = s.open(ctx, scope, document, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		comment, err = idempotency.Do(ctx, tx, request, func() (openapi.Comment, error) {
			return insert(ctx, store.New(tx), scope, document, body)
		})
		return err
	})
	return comment, err
}

func insert(ctx context.Context, queries *store.Queries, scope database.Scope, document Document, body string) (openapi.Comment, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return openapi.Comment{}, fmt.Errorf("create comment ID: %w", err)
	}
	createdAt, err := queries.InsertComment(ctx, store.InsertCommentParams{
		ID: id, OrganizationID: scope.OrganizationID, Body: body, AuthorID: scope.UserID,
		RequisitionID: document.Requisition, PurchaseOrderID: document.PurchaseOrder, InvoiceID: document.Invoice,
	})
	if err != nil {
		return openapi.Comment{}, fmt.Errorf("add comment: %w", err)
	}
	name, err := queries.UserName(ctx, scope.UserID)
	if err != nil {
		return openapi.Comment{}, fmt.Errorf("load author: %w", err)
	}
	return openapi.Comment{Id: id, Body: body, Author: openapi.UserRef{Id: scope.UserID, DisplayName: name}, CreatedAt: createdAt}, nil
}

// Comments returns one page of a document's comments.
func (s *Service) Comments(ctx context.Context, scope database.Scope, document Document, page pagination.Page) (comments []openapi.Comment, next *string, err error) {
	err = s.open(ctx, scope, document, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		rows, err := store.New(tx).ListComments(ctx, store.ListCommentsParams{
			OrganizationID: scope.OrganizationID, RequisitionID: document.Requisition, PurchaseOrderID: document.PurchaseOrder,
			InvoiceID: document.Invoice, BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list comments: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(c store.ListCommentsRow) (time.Time, uuid.UUID) { return c.CreatedAt, c.ID })
		comments = make([]openapi.Comment, len(rows))
		for i, c := range rows {
			comments[i] = openapi.Comment{Id: c.ID, Body: c.Body, Author: openapi.UserRef{Id: c.AuthorID, DisplayName: c.AuthorName}, CreatedAt: c.CreatedAt}
		}
		return err
	})
	return comments, next, err
}

// Timeline returns one page of a document's history.
func (s *Service) Timeline(ctx context.Context, scope database.Scope, document Document, page pagination.Page) (entries []openapi.TimelineEntry, next *string, err error) {
	err = s.open(ctx, scope, document, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		rows, err := store.New(tx).Timeline(ctx, store.TimelineParams{
			OrganizationID: scope.OrganizationID, DocumentID: document.id(),
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("load timeline: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(e store.TimelineRow) (time.Time, uuid.UUID) { return e.CreatedAt, e.ID })
		entries = make([]openapi.TimelineEntry, len(rows))
		for i, row := range rows {
			entries[i] = toEntry(row)
		}
		return err
	})
	return entries, next, err
}

func (d Document) id() uuid.UUID {
	switch {
	case d.PurchaseOrder != nil:
		return *d.PurchaseOrder
	case d.Invoice != nil:
		return *d.Invoice
	default:
		return *d.Requisition
	}
}

func toEntry(e store.TimelineRow) openapi.TimelineEntry {
	entry := openapi.TimelineEntry{
		Id: e.ID, Action: e.Action, EntityType: e.EntityType, EntityId: e.EntityID, CreatedAt: e.CreatedAt,
		Step: optional(e.Step), Reason: optional(e.Reason), FileName: optional(e.FileName), Decision: (*openapi.TimelineEntryDecision)(optional(e.Decision)),
	}
	if e.ActorID != nil && e.ActorName != nil {
		entry.Actor = &openapi.UserRef{Id: *e.ActorID, DisplayName: *e.ActorName}
	}
	return entry
}

func optional(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}
