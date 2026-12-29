// Package attachment adds files to documents. Nobody can download a file before the worker
// has checked it. See ADR 0017.
package attachment

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/attachment/store"
	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/pagination"
)

const (
	uploadValidFor   = 10 * time.Minute
	downloadValidFor = time.Minute
	forgetAfter      = 24 * time.Hour // an announced file that never came
	maxPerDocument   = 50
)

// Signer creates URLs with which a browser talks to the storage service directly.
type Signer interface {
	SignUpload(ctx context.Context, key string, size int64, validFor time.Duration) (string, error)
	SignDownload(ctx context.Context, key, fileName, contentType string, validFor time.Duration) (string, error)
}

// Service implements the use cases of this module.
type Service struct {
	guard  *authorization.Guard
	signer Signer
}

// NewService returns a Service.
func NewService(guard *authorization.Guard, signer Signer) *Service {
	return &Service{guard: guard, signer: signer}
}

// Initiate announces a file and returns where to upload it.
func (s *Service) Initiate(ctx context.Context, scope database.Scope, input openapi.AttachmentInput) (result openapi.InitiatedAttachment, err error) {
	name, err := parseName(input.FileName)
	if err != nil {
		return result, err
	}
	doc, err := newDocument(input.SubjectType, input.SubjectId)
	if err != nil {
		return result, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return result, fmt.Errorf("create attachment ID: %w", err)
	}
	now, objectKey := time.Now(), uuid.New()
	expiresAt := now.Add(uploadValidFor).Truncate(time.Second)
	err = s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		if err := doc.requireWrite(ctx, tx, actor); err != nil {
			return err
		}
		queries := store.New(tx)
		if err := requireSpace(ctx, queries, scope.OrganizationID, doc); err != nil {
			return err
		}
		err := queries.InsertAttachment(ctx, store.InsertAttachmentParams{
			ID: id, OrganizationID: scope.OrganizationID, RequisitionID: doc.Requisition, PurchaseOrderID: doc.PurchaseOrder,
			GoodsReceiptID: doc.GoodsReceipt, InvoiceID: doc.Invoice, FileName: name, ObjectKey: objectKey,
			SizeBytes: input.SizeBytes, UploadExpiresAt: expiresAt, UploadedBy: scope.UserID,
		})
		if err != nil {
			return fmt.Errorf("announce attachment: %w", err)
		}
		err = queries.InsertJob(ctx, store.InsertJobParams{
			AttachmentID: id, OrganizationID: scope.OrganizationID, AvailableAt: now.Add(forgetAfter),
		})
		if err != nil {
			return fmt.Errorf("plan clean-up of attachment: %w", err)
		}
		row, err := find(ctx, queries, scope, id)
		result.Attachment = toView(row)
		return err
	})
	if err != nil {
		return result, err
	}
	url, err := s.signer.SignUpload(ctx, uploadKey(scope.OrganizationID, objectKey), input.SizeBytes, uploadValidFor)
	result.Upload = openapi.SignedUrl{Url: url, ExpiresAt: expiresAt}
	return result, err
}

// requireSpace keeps one document from filling the storage. Simultaneous uploads may exceed
// the limit by a few files, which does no harm.
func requireSpace(ctx context.Context, queries *store.Queries, organizationID uuid.UUID, doc document) error {
	count, err := queries.CountAttachments(ctx, store.CountAttachmentsParams{
		OrganizationID: organizationID, RequisitionID: doc.Requisition, PurchaseOrderID: doc.PurchaseOrder,
		GoodsReceiptID: doc.GoodsReceipt, InvoiceID: doc.Invoice,
	})
	if err != nil {
		return fmt.Errorf("count attachments: %w", err)
	}
	if count >= maxPerDocument {
		return apperr.Rule("too_many_files", "This document already has 50 files.")
	}
	return nil
}

// Complete hands an uploaded file over to the worker. A repeat changes nothing.
func (s *Service) Complete(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.Attachment, err error) {
	err = s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		queries := store.New(tx)
		row, err := visible(ctx, tx, actor, scope, id)
		if err != nil {
			return err
		}
		if row.UploadedBy != scope.UserID {
			return apperr.Forbidden("Only the person who uploaded the file can do this.")
		}
		if err := documentOf(row).requireWrite(ctx, tx, actor); err != nil {
			return err
		}
		changed, err := queries.MarkUploaded(ctx, store.MarkUploadedParams{OrganizationID: scope.OrganizationID, ID: id})
		if err != nil {
			return fmt.Errorf("complete attachment: %w", err)
		}
		if changed > 0 {
			if err := startCheck(ctx, tx, scope, row); err != nil {
				return err
			}
		}
		row, err = find(ctx, queries, scope, id)
		view = toView(row)
		return err
	})
	return view, err
}

func startCheck(ctx context.Context, tx pgx.Tx, scope database.Scope, row store.ListAttachmentsRow) error {
	err := store.New(tx).JobDueNow(ctx, store.JobDueNowParams{OrganizationID: scope.OrganizationID, AttachmentID: row.ID})
	if err != nil {
		return fmt.Errorf("queue attachment check: %w", err)
	}
	subject, subjectID := documentOf(row).subject()
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "attachment.upload",
		EntityType: entityType, EntityID: row.ID,
		After: map[string]any{"file_name": row.FileName, "subject_type": subject, "subject_id": subjectID},
	})
}

// Get returns one attachment.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.Attachment, err error) {
	err = s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		row, err := visible(ctx, tx, actor, scope, id)
		if err != nil {
			return err
		}
		view = toView(row)
		return nil
	})
	return view, err
}

// Download returns a short-lived URL for a file that was checked.
func (s *Service) Download(ctx context.Context, scope database.Scope, id uuid.UUID) (signed openapi.SignedUrl, err error) {
	var row store.ListAttachmentsRow
	err = s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		row, err = visible(ctx, tx, actor, scope, id)
		return err
	})
	if err != nil {
		return signed, err
	}
	if row.State != string(openapi.AttachmentStateCLEAN) || row.ContentType == nil {
		return signed, apperr.Conflict("invalid_state", "Only files that passed the virus scan can be downloaded.")
	}
	signed.ExpiresAt = time.Now().Add(downloadValidFor).Truncate(time.Second)
	key := cleanKey(scope.OrganizationID, row.ObjectKey, hex.EncodeToString(row.Sha256))
	signed.Url, err = s.signer.SignDownload(ctx, key, row.FileName, *row.ContentType, downloadValidFor)
	return signed, err
}

// List returns one page of a document's files.
func (s *Service) List(ctx context.Context, scope database.Scope, doc document, page pagination.Page) (list []openapi.Attachment, next *string, err error) {
	err = s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		if err := doc.requireRead(ctx, tx, actor); err != nil {
			return err
		}
		rows, err := store.New(tx).ListAttachments(ctx, store.ListAttachmentsParams{
			OrganizationID: scope.OrganizationID, RequisitionID: doc.Requisition, PurchaseOrderID: doc.PurchaseOrder,
			GoodsReceiptID: doc.GoodsReceipt, InvoiceID: doc.Invoice, ViewerID: scope.UserID,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list attachments: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(a store.ListAttachmentsRow) (time.Time, uuid.UUID) { return a.CreatedAt, a.ID })
		list = make([]openapi.Attachment, len(rows))
		for i, row := range rows {
			list[i] = toView(row)
		}
		return err
	})
	return list, next, err
}

// visible loads an attachment. To anyone who may not read its document it does not exist.
func visible(ctx context.Context, tx pgx.Tx, actor authorization.Actor, scope database.Scope, id uuid.UUID) (store.ListAttachmentsRow, error) {
	row, err := find(ctx, store.New(tx), scope, id)
	if err != nil {
		return row, err
	}
	err = documentOf(row).requireRead(ctx, tx, actor)
	if _, refused := errors.AsType[*apperr.Error](err); refused {
		return row, apperr.NotFound()
	}
	return row, err
}

func find(ctx context.Context, queries *store.Queries, scope database.Scope, id uuid.UUID) (store.ListAttachmentsRow, error) {
	rows, err := queries.ListAttachments(ctx, store.ListAttachmentsParams{
		OrganizationID: scope.OrganizationID, ID: &id, ViewerID: scope.UserID, RowLimit: 1,
	})
	if err != nil {
		return store.ListAttachmentsRow{}, fmt.Errorf("load attachment: %w", err)
	}
	if len(rows) == 0 {
		return store.ListAttachmentsRow{}, apperr.NotFound()
	}
	return rows[0], nil
}

func documentOf(row store.ListAttachmentsRow) document {
	return document{Requisition: row.RequisitionID, PurchaseOrder: row.PurchaseOrderID, GoodsReceipt: row.GoodsReceiptID, Invoice: row.InvoiceID}
}

func toView(row store.ListAttachmentsRow) openapi.Attachment {
	if row.ID == uuid.Nil {
		return openapi.Attachment{}
	}
	subject, subjectID := documentOf(row).subject()
	view := openapi.Attachment{
		Id: row.ID, SubjectType: subject, SubjectId: subjectID, FileName: row.FileName, SizeBytes: row.SizeBytes,
		State: openapi.AttachmentState(row.State), RejectionReason: (*openapi.AttachmentRejection)(row.RejectionReason),
		ContentType: row.ContentType, UploadedBy: openapi.UserRef{Id: row.UploadedBy, DisplayName: row.UploadedByName}, CreatedAt: row.CreatedAt,
	}
	if row.Sha256 != nil {
		fingerprint := hex.EncodeToString(row.Sha256)
		view.Sha256 = &fingerprint
	}
	return view
}
