package notification

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/notification/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/outbox"
)

// planner decides whom to tell about one event.
type planner func(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error)

// planners lists the events that somebody is told about. See LLD section 10.
var planners = map[string]planner{
	"requisition.submitted":      afterRequisitionSubmitted,
	"po.submitted":               afterOrderSubmitted,
	"approval.decided":           afterDecision,
	"budget_adjustment.proposed": afterBudgetProposal,
	"budget_adjustment.decided":  afterBudgetDecision,
	"po.issued":                  afterOrderIssued,
	"receipt.posted":             afterReceipt,
	"invoice.exception":          afterInvoiceException,
	"invoice.authorized":         afterInvoiceAuthorized,
}

// Handle implements outbox.Handler. It runs in the event's transaction, so a crash leaves
// either all notifications of an event or none.
func Handle(ctx context.Context, tx pgx.Tx, event outbox.Delivery) error {
	plan, ok := planners[event.EventType]
	if !ok {
		return nil
	}
	queries := store.New(tx)
	notices, err := plan(ctx, queries, event)
	if err != nil {
		return err
	}
	// Someone chosen twice gets the first notice only, so the most personal one comes first.
	for _, n := range notices {
		if n.Key == "" {
			n.Key = "event:" + event.ID.String()
		}
		if err := send(ctx, queries, event.OrganizationID, event.ActorID, n); err != nil {
			return err
		}
	}
	return nil
}

// approvalNeeded tells the approvers of a task. The key is the task, because two events can
// lead to the same one.
func approvalNeeded(about document, task *uuid.UUID) []notice {
	if task == nil {
		return nil
	}
	return []notice{{
		Kind: openapi.NotificationKindAPPROVALNEEDED, About: about, Key: "task:" + task.String(),
		To: audience{Task: task, Holding: authorization.ApprovalDecide},
	}}
}

func afterRequisitionSubmitted(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	about, err := loadRequisition(ctx, queries, event.OrganizationID, event.AggregateID)
	if err != nil {
		return nil, err
	}
	task, err := openTask(ctx, queries, event.OrganizationID, about.ID)
	return approvalNeeded(about, task), err
}

func afterOrderSubmitted(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	order, err := loadOrder(ctx, queries, event.OrganizationID, event.AggregateID)
	if err != nil {
		return nil, err
	}
	task, err := openTask(ctx, queries, event.OrganizationID, event.AggregateID)
	return approvalNeeded(orderDocument(event.AggregateID, order.ProjectID, order.Number, order.RequisitionNumber), task), err
}

func afterDecision(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	task, err := queries.DecidedTask(ctx, store.DecidedTaskParams{OrganizationID: event.OrganizationID, ID: event.AggregateID})
	if err != nil {
		return nil, fmt.Errorf("load decided task %s: %w", event.AggregateID, err)
	}
	about, owner, err := decidedDocument(ctx, queries, event.OrganizationID, task)
	if err != nil {
		return nil, err
	}
	approved := task.State == string(openapi.ApprovalTaskStateAPPROVED)
	if approved && !task.IsLast {
		next, err := openTask(ctx, queries, event.OrganizationID, about.ID)
		return approvalNeeded(about, next), err
	}
	if !approved {
		return []notice{{Kind: openapi.NotificationKindREJECTED, About: about, To: audience{User: &owner}}}, nil
	}
	notices := []notice{{Kind: openapi.NotificationKindAPPROVED, About: about, To: audience{User: &owner}}}
	if task.RequisitionID != nil {
		notices = append(notices, notice{Kind: openapi.NotificationKindREADYTOORDER, About: about, To: audience{Holding: authorization.POManage}})
	}
	return notices, nil
}

// decidedDocument returns what a task was about and who is waiting for the outcome.
func decidedDocument(ctx context.Context, queries *store.Queries, organizationID uuid.UUID, task store.DecidedTaskRow) (about document, owner uuid.UUID, err error) {
	if task.RequisitionID != nil {
		about, err = loadRequisition(ctx, queries, organizationID, *task.RequisitionID)
		if err != nil {
			return document{}, uuid.Nil, err
		}
		return about, *about.Owner, nil
	}
	if task.PurchaseOrderID == nil {
		return document{}, uuid.Nil, fmt.Errorf("approval task without a document")
	}
	order, err := loadOrder(ctx, queries, organizationID, *task.PurchaseOrderID)
	if err != nil {
		return document{}, uuid.Nil, err
	}
	return orderDocument(*task.PurchaseOrderID, order.ProjectID, order.Number, order.RequisitionNumber), order.CreatedBy, nil
}

func loadBudgetChange(ctx context.Context, queries *store.Queries, event outbox.Delivery) (document, store.AdjustmentSubjectRow, error) {
	change, err := queries.AdjustmentSubject(ctx, store.AdjustmentSubjectParams{OrganizationID: event.OrganizationID, ID: event.AggregateID})
	if err != nil {
		return document{}, change, fmt.Errorf("load budget adjustment %s: %w", event.AggregateID, err)
	}
	return document{
		Type: openapi.NotificationSubjectBUDGET, ID: change.BudgetID, ProjectID: change.ProjectID, Permission: authorization.BudgetRead,
		Label: "Budget " + shorten(change.ProjectCode+" / "+change.CategoryName),
	}, change, nil
}

func afterBudgetProposal(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	about, change, err := loadBudgetChange(ctx, queries, event)
	if err != nil || change.State != string(openapi.BudgetAdjustmentStatePENDING) {
		return nil, err
	}
	return []notice{{Kind: openapi.NotificationKindBUDGETCHANGEPROPOSED, About: about, To: audience{Holding: authorization.BudgetApprove}}}, nil
}

func afterBudgetDecision(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	about, change, err := loadBudgetChange(ctx, queries, event)
	if err != nil {
		return nil, err
	}
	kind := openapi.NotificationKindBUDGETCHANGEAPPROVED
	if change.State == string(openapi.BudgetAdjustmentStateREJECTED) {
		kind = openapi.NotificationKindBUDGETCHANGEREJECTED
	}
	return []notice{{Kind: kind, About: about, To: audience{User: &change.ProposedBy}}}, nil
}

// Requesters usually may not read orders, so they are told about their requisition.
func afterOrderIssued(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	order, err := loadOrder(ctx, queries, event.OrganizationID, event.AggregateID)
	if err != nil {
		return nil, err
	}
	return []notice{
		{
			Kind: openapi.NotificationKindORDERPLACED, To: audience{User: &order.RequesterID},
			About: requisitionDocument(order.RequisitionID, order.ProjectID, order.RequesterID, order.RequisitionNumber),
		},
		{
			Kind: openapi.NotificationKindORDERISSUED, To: audience{Holding: authorization.ReceiptPost},
			About: orderDocument(event.AggregateID, order.ProjectID, order.Number, order.RequisitionNumber),
		},
	}, nil
}

func afterReceipt(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	orderID, err := queries.OrderOfReceipt(ctx, store.OrderOfReceiptParams{OrganizationID: event.OrganizationID, ID: event.AggregateID})
	if err != nil {
		return nil, fmt.Errorf("load receipt %s: %w", event.AggregateID, err)
	}
	order, err := loadOrder(ctx, queries, event.OrganizationID, orderID)
	if err != nil {
		return nil, err
	}
	return []notice{
		{
			Kind: openapi.NotificationKindGOODSRECEIVED, To: audience{User: &order.RequesterID},
			About: requisitionDocument(order.RequisitionID, order.ProjectID, order.RequesterID, order.RequisitionNumber),
		},
		{
			Kind: openapi.NotificationKindGOODSRECEIVED, To: audience{User: &order.CreatedBy},
			About: orderDocument(orderID, order.ProjectID, order.Number, order.RequisitionNumber),
		},
	}, nil
}

func loadInvoice(ctx context.Context, queries *store.Queries, event outbox.Delivery) (document, uuid.UUID, error) {
	invoice, err := queries.InvoiceSubject(ctx, store.InvoiceSubjectParams{OrganizationID: event.OrganizationID, ID: event.AggregateID})
	if err != nil {
		return document{}, uuid.Nil, fmt.Errorf("load invoice %s: %w", event.AggregateID, err)
	}
	return document{
		Type: openapi.NotificationSubjectINVOICE, ID: event.AggregateID, ProjectID: invoice.ProjectID, Permission: authorization.InvoiceRead,
		Label: fmt.Sprintf("Invoice %s for %s", shorten(invoice.SupplierNumber), text(invoice.OrderNumber)),
	}, invoice.EnteredBy, nil
}

func afterInvoiceException(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	about, enteredBy, err := loadInvoice(ctx, queries, event)
	if err != nil {
		return nil, err
	}
	return []notice{{Kind: openapi.NotificationKindINVOICEEXCEPTION, About: about, To: audience{User: &enteredBy}}}, nil
}

func afterInvoiceAuthorized(ctx context.Context, queries *store.Queries, event outbox.Delivery) ([]notice, error) {
	about, _, err := loadInvoice(ctx, queries, event)
	if err != nil {
		return nil, err
	}
	return []notice{{Kind: openapi.NotificationKindINVOICEAUTHORIZED, About: about, To: audience{Holding: authorization.PaymentRecord}}}, nil
}
