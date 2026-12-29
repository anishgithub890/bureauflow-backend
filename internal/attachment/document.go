package attachment

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/invoice"
	"bureauflow/internal/openapi"
	"bureauflow/internal/purchaseorder"
	"bureauflow/internal/receiving"
	"bureauflow/internal/requisition"
)

// document is what a file belongs to. Exactly one ID is set.
type document struct {
	Requisition, PurchaseOrder, GoodsReceipt, Invoice *uuid.UUID
}

func newDocument(subject openapi.AttachmentSubject, id uuid.UUID) (document, error) {
	switch subject {
	case openapi.AttachmentSubjectREQUISITION:
		return document{Requisition: &id}, nil
	case openapi.AttachmentSubjectPURCHASEORDER:
		return document{PurchaseOrder: &id}, nil
	case openapi.AttachmentSubjectGOODSRECEIPT:
		return document{GoodsReceipt: &id}, nil
	case openapi.AttachmentSubjectINVOICE:
		return document{Invoice: &id}, nil
	default:
		return document{}, fmt.Errorf("unknown attachment subject %q", subject)
	}
}

func (d document) subject() (openapi.AttachmentSubject, uuid.UUID) {
	switch {
	case d.Requisition != nil:
		return openapi.AttachmentSubjectREQUISITION, *d.Requisition
	case d.PurchaseOrder != nil:
		return openapi.AttachmentSubjectPURCHASEORDER, *d.PurchaseOrder
	case d.GoodsReceipt != nil:
		return openapi.AttachmentSubjectGOODSRECEIPT, *d.GoodsReceipt
	default:
		return openapi.AttachmentSubjectINVOICE, *d.Invoice
	}
}

// requireRead refuses actors who may not read the document.
func (d document) requireRead(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
	permission := d.readPermission()
	if err := actor.Require(permission); err != nil {
		return err
	}
	if d.Requisition != nil {
		return requisition.Directory{}.RequireVisible(ctx, tx, actor, *d.Requisition)
	}
	return d.requireReach(ctx, tx, actor, permission)
}

// requireWrite also refuses actors who may not add files to it.
func (d document) requireWrite(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
	if err := d.requireRead(ctx, tx, actor); err != nil {
		return err
	}
	permission := d.writePermission()
	if err := actor.Require(permission); err != nil {
		return err
	}
	if d.Requisition != nil {
		return requisition.Directory{}.RequireOwn(ctx, tx, actor, *d.Requisition)
	}
	// A second role may allow reading more projects than writing.
	return d.requireReach(ctx, tx, actor, permission)
}

func (d document) requireReach(ctx context.Context, tx pgx.Tx, actor authorization.Actor, permission authorization.Permission) error {
	assignedTo := actor.AssignedTo(permission)
	switch {
	case d.PurchaseOrder != nil:
		return purchaseorder.Directory{}.RequireVisible(ctx, tx, actor.OrganizationID, *d.PurchaseOrder, assignedTo)
	case d.GoodsReceipt != nil:
		return receiving.Directory{}.RequireVisible(ctx, tx, actor.OrganizationID, *d.GoodsReceipt, assignedTo)
	default:
		return invoice.Directory{}.RequireVisible(ctx, tx, actor.OrganizationID, *d.Invoice, assignedTo)
	}
}

func (d document) readPermission() authorization.Permission {
	switch {
	case d.Requisition != nil:
		return authorization.RequisitionRead
	case d.Invoice != nil:
		return authorization.InvoiceRead
	default:
		return authorization.PORead
	}
}

func (d document) writePermission() authorization.Permission {
	switch {
	case d.Requisition != nil:
		return authorization.RequisitionCreate
	case d.PurchaseOrder != nil:
		return authorization.POManage
	case d.GoodsReceipt != nil:
		return authorization.ReceiptPost
	default:
		return authorization.InvoiceEnter
	}
}
