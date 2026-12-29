// Package notification tells members what happened to documents they may read. The worker
// turns events into notifications and emails; the API shows members their own.
package notification

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/authorization"
	"bureauflow/internal/notification/store"
	"bureauflow/internal/openapi"
)

// maxLabelLength keeps a long invoice number from filling an email subject.
const maxLabelLength = 60

// document is what a notification is about. Only members who may read it are told.
type document struct {
	Type       openapi.NotificationSubject
	ID         uuid.UUID
	Label      string
	ProjectID  uuid.UUID
	Permission authorization.Permission // needed to read it
	Owner      *uuid.UUID               // may read it as their own
}

// audience chooses members. Every field that is set must apply.
type audience struct {
	User    *uuid.UUID
	Holding authorization.Permission
	Task    *uuid.UUID // its approvers
}

// notice is one message to an audience. Nobody receives the same key twice.
type notice struct {
	Kind  openapi.NotificationKind
	About document
	To    audience
	Key   string
}

// titles are the words for each kind. The document's label comes first.
var titles = map[openapi.NotificationKind]string{
	openapi.NotificationKindAPPROVALNEEDED:       "%s needs your approval",
	openapi.NotificationKindAPPROVED:             "%s was approved",
	openapi.NotificationKindREJECTED:             "%s was rejected",
	openapi.NotificationKindREADYTOORDER:         "%s is approved and ready to order",
	openapi.NotificationKindBUDGETCHANGEPROPOSED: "%s: a change needs your approval",
	openapi.NotificationKindBUDGETCHANGEAPPROVED: "%s: your change was approved",
	openapi.NotificationKindBUDGETCHANGEREJECTED: "%s: your change was rejected",
	openapi.NotificationKindORDERPLACED:          "%s has been ordered",
	openapi.NotificationKindORDERISSUED:          "%s was issued to the supplier",
	openapi.NotificationKindGOODSRECEIVED:        "%s: goods were received",
	openapi.NotificationKindINVOICEEXCEPTION:     "%s does not match its order",
	openapi.NotificationKindINVOICEAUTHORIZED:    "%s is ready for payment",
	openapi.NotificationKindAPPROVALOVERDUE:      "%s is still waiting for your approval",
	openapi.NotificationKindREQUESTOVERDUE:       "%s is past its required date and not ordered yet",
	openapi.NotificationKindDELIVERYOVERDUE:      "%s is past its delivery date",
}

// send stores a notice for its audience, except for the person who caused it.
func send(ctx context.Context, queries *store.Queries, organizationID uuid.UUID, actor *uuid.UUID, n notice) error {
	title, known := titles[n.Kind]
	if !known {
		return fmt.Errorf("no words for notification kind %q", n.Kind)
	}
	if n.To == (audience{}) {
		return errors.New("a notification needs an audience")
	}
	var holding *string
	if n.To.Holding != "" {
		holding = (*string)(&n.To.Holding)
	}
	_, err := queries.Notify(ctx, store.NotifyParams{
		OrganizationID: organizationID, Kind: string(n.Kind), Title: fmt.Sprintf(title, n.About.Label), DedupeKey: n.Key,
		SubjectType: string(n.About.Type), SubjectID: n.About.ID, ProjectID: n.About.ProjectID,
		ReadPermission: string(n.About.Permission), OwnerID: n.About.Owner,
		UserID: n.To.User, Holding: holding, TaskID: n.To.Task, ActorID: actor,
	})
	if err != nil {
		return fmt.Errorf("notify about %s: %w", n.Kind, err)
	}
	return nil
}

func requisitionDocument(id, projectID, requesterID uuid.UUID, number *string) document {
	return document{
		Type: openapi.NotificationSubjectREQUISITION, ID: id, Label: "Requisition " + text(number),
		ProjectID: projectID, Permission: authorization.RequisitionRead, Owner: &requesterID,
	}
}

// orderDocument names an order by its requisition until it has its own number.
func orderDocument(id, projectID uuid.UUID, number, requisitionNumber *string) document {
	label := "Purchase order " + text(number)
	if number == nil {
		label = "Purchase order for " + text(requisitionNumber)
	}
	return document{
		Type: openapi.NotificationSubjectPURCHASEORDER, ID: id, Label: label,
		ProjectID: projectID, Permission: authorization.PORead,
	}
}

func text(value *string) string {
	if value == nil {
		return "without a number"
	}
	return *value
}

// shorten makes text that a person typed safe for one line of an email.
func shorten(value string) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	if len(runes) <= maxLabelLength {
		return string(runes)
	}
	return string(runes[:maxLabelLength-1]) + "…"
}

func loadRequisition(ctx context.Context, queries *store.Queries, organizationID, id uuid.UUID) (document, error) {
	r, err := queries.RequisitionSubject(ctx, store.RequisitionSubjectParams{OrganizationID: organizationID, ID: id})
	if err != nil {
		return document{}, fmt.Errorf("load requisition %s: %w", id, err)
	}
	return requisitionDocument(id, r.ProjectID, r.RequesterID, r.Number), nil
}

func loadOrder(ctx context.Context, queries *store.Queries, organizationID, id uuid.UUID) (store.OrderSubjectRow, error) {
	order, err := queries.OrderSubject(ctx, store.OrderSubjectParams{OrganizationID: organizationID, ID: id})
	if err != nil {
		return store.OrderSubjectRow{}, fmt.Errorf("load purchase order %s: %w", id, err)
	}
	return order, nil
}

// openTask returns the task waiting on a document, or nil if there is none any more.
func openTask(ctx context.Context, queries *store.Queries, organizationID, documentID uuid.UUID) (*uuid.UUID, error) {
	task, err := queries.OpenTask(ctx, store.OpenTaskParams{OrganizationID: organizationID, DocumentID: documentID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find open approval task: %w", err)
	}
	return &task, nil
}
