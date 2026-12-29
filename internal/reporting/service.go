// Package reporting answers questions across modules. It only reads, and shows a member no
// more than the lists of documents do.
package reporting

import (
	"context"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/reporting/store"
)

const (
	timeLimit        = "5s"
	codeTookTooLong  = "57014"
	maxRows          = 10_000
	maxItemsPerGroup = 100
)

// The rules of the overdue_items view.
const (
	ruleApproval = "APPROVAL"
	ruleRequest  = "REQUEST"
	ruleDelivery = "DELIVERY"
)

// Service implements the use cases of this module.
type Service struct{ guard *authorization.Guard }

// NewService returns a Service.
func NewService(guard *authorization.Guard) *Service { return &Service{guard: guard} }

// run gives a report a time limit, so that it cannot slow down everyone else.
func (s *Service) run(ctx context.Context, scope database.Scope, work func(ctx context.Context, tx pgx.Tx, queries *store.Queries, actor authorization.Actor) error) error {
	err := s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		queries := store.New(tx)
		if err := queries.LimitDuration(ctx, timeLimit); err != nil {
			return fmt.Errorf("limit report duration: %w", err)
		}
		return work(ctx, tx, queries, actor)
	})
	if database.SQLState(err) == codeTookTooLong {
		return fmt.Errorf("%w: %w", apperr.Unavailable("The report took too long. Please choose one project or try again later."), err)
	}
	return err
}

// Dashboard returns the sections that the caller may see.
func (s *Service) Dashboard(ctx context.Context, scope database.Scope) (dashboard openapi.Dashboard, err error) {
	err = s.run(ctx, scope, func(ctx context.Context, _ pgx.Tx, queries *store.Queries, actor authorization.Actor) error {
		if dashboard.Budget, err = budgetFigures(ctx, queries, actor); err != nil {
			return err
		}
		if dashboard.Requisitions, err = requestFigures(ctx, queries, actor); err != nil {
			return err
		}
		if dashboard.PurchaseOrders, err = orderFigures(ctx, queries, actor); err != nil {
			return err
		}
		dashboard.Invoices, err = invoiceFigures(ctx, queries, actor)
		return err
	})
	return dashboard, err
}

func budgetFigures(ctx context.Context, queries *store.Queries, actor authorization.Actor) (*openapi.BudgetFigures, error) {
	if !actor.Can(authorization.BudgetRead) {
		return nil, nil
	}
	b, err := queries.BudgetFigures(ctx, store.BudgetFiguresParams{
		OrganizationID: actor.OrganizationID, AssignedTo: actor.AssignedTo(authorization.BudgetRead),
	})
	if err != nil {
		return nil, fmt.Errorf("sum budgets: %w", err)
	}
	return &openapi.BudgetFigures{
		AllocatedMinor: b.Allocated, ReservedMinor: b.Reserved, CommittedMinor: b.Committed, SpentMinor: b.Spent,
		AvailableMinor: b.Allocated - b.Reserved - b.Committed - b.Spent,
	}, nil
}

func requestFigures(ctx context.Context, queries *store.Queries, actor authorization.Actor) (*openapi.RequestFigures, error) {
	if !actor.Can(authorization.RequisitionRead) {
		return nil, nil
	}
	params := store.RequestFiguresParams{OrganizationID: actor.OrganizationID}
	if assignedTo := actor.AssignedTo(authorization.RequisitionRead); assignedTo != nil {
		params.Owner = &actor.UserID
		if !actor.OwnOnly(authorization.RequisitionRead) {
			params.AssignedTo = assignedTo
		}
	}
	r, err := queries.RequestFigures(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("summarize requisitions: %w", err)
	}
	late, err := countLate(ctx, queries, actor, ruleRequest)
	if err != nil {
		return nil, err
	}
	figures := openapi.RequestFigures{InReviewCount: int(r.InReview), LateCount: late, ApprovalTime: openapi.ApprovalTime{ApprovedCount: int(r.Approved)}}
	if r.Approved > 0 {
		figures.ApprovalTime.AverageMinutes = wholeMinutes(r.AverageMinutes)
		figures.ApprovalTime.MedianMinutes = wholeMinutes(r.MedianMinutes)
		figures.ApprovalTime.P90Minutes = wholeMinutes(r.P90Minutes)
	}
	return &figures, nil
}

func wholeMinutes(minutes float64) *int {
	rounded := int(math.Round(minutes))
	return &rounded
}

func orderFigures(ctx context.Context, queries *store.Queries, actor authorization.Actor) (*openapi.OrderFigures, error) {
	if !actor.Can(authorization.PORead) {
		return nil, nil
	}
	o, err := queries.OrderFigures(ctx, store.OrderFiguresParams{
		OrganizationID: actor.OrganizationID, AssignedTo: actor.AssignedTo(authorization.PORead),
	})
	if err != nil {
		return nil, fmt.Errorf("summarize purchase orders: %w", err)
	}
	late, err := countLate(ctx, queries, actor, ruleDelivery)
	if err != nil {
		return nil, err
	}
	return &openapi.OrderFigures{OpenCount: int(o.OpenOrders), OpenCommitmentMinor: o.Committed, LateDeliveryCount: late}, nil
}

func invoiceFigures(ctx context.Context, queries *store.Queries, actor authorization.Actor) (*openapi.InvoiceFigures, error) {
	if !actor.Can(authorization.InvoiceRead) {
		return nil, nil
	}
	count, err := queries.InvoiceExceptions(ctx, store.InvoiceExceptionsParams{
		OrganizationID: actor.OrganizationID, AssignedTo: actor.AssignedTo(authorization.InvoiceRead),
	})
	if err != nil {
		return nil, fmt.Errorf("count invoice exceptions: %w", err)
	}
	return &openapi.InvoiceFigures{ExceptionCount: int(count)}, nil
}

// late returns the oldest late documents that the actor may read.
func late(ctx context.Context, queries *store.Queries, actor authorization.Actor, rule string, projectID *uuid.UUID, limit int32) ([]store.OverdueRowsRow, error) {
	rows, err := queries.OverdueRows(ctx, store.OverdueRowsParams{
		OrganizationID: actor.OrganizationID, MembershipID: actor.MembershipID, Rule: rule, ProjectID: projectID, RowLimit: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("find late documents: %w", err)
	}
	return rows, nil
}

func countLate(ctx context.Context, queries *store.Queries, actor authorization.Actor, rule string) (int, error) {
	rows, err := late(ctx, queries, actor, rule, nil, 1)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return int(rows[0].Total), nil
}

// Spend returns budgets and spending by project and category.
func (s *Service) Spend(ctx context.Context, scope database.Scope, projectID *uuid.UUID) (report openapi.SpendReport, err error) {
	err = s.run(ctx, scope, func(ctx context.Context, _ pgx.Tx, queries *store.Queries, actor authorization.Actor) error {
		report, err = spend(ctx, queries, actor, projectID)
		return err
	})
	return report, err
}

func spend(ctx context.Context, queries *store.Queries, actor authorization.Actor, projectID *uuid.UUID) (report openapi.SpendReport, err error) {
	if err := actor.Require(authorization.BudgetRead); err != nil {
		return report, err
	}
	rows, err := queries.SpendRows(ctx, store.SpendRowsParams{
		OrganizationID: actor.OrganizationID, AssignedTo: actor.AssignedTo(authorization.BudgetRead), ProjectID: projectID, RowLimit: maxRows + 1,
	})
	if err != nil {
		return report, fmt.Errorf("load spending: %w", err)
	}
	if err := requireSize(len(rows)); err != nil {
		return report, err
	}
	report.Rows = make([]openapi.SpendRow, len(rows))
	for i, r := range rows {
		available := r.AllocatedMinor - r.ReservedMinor - r.CommittedMinor - r.SpentMinor
		report.Rows[i] = openapi.SpendRow{
			BudgetId: r.ID, ProjectId: r.ProjectID, ProjectCode: r.ProjectCode, ProjectName: r.ProjectName,
			CostCategoryId: r.CostCategoryID, CostCategoryName: r.CategoryName, AllocatedMinor: r.AllocatedMinor,
			ReservedMinor: r.ReservedMinor, CommittedMinor: r.CommittedMinor, SpentMinor: r.SpentMinor, AvailableMinor: available,
		}
		report.Total = openapi.BudgetFigures{
			AllocatedMinor: report.Total.AllocatedMinor + r.AllocatedMinor, ReservedMinor: report.Total.ReservedMinor + r.ReservedMinor,
			CommittedMinor: report.Total.CommittedMinor + r.CommittedMinor, SpentMinor: report.Total.SpentMinor + r.SpentMinor,
			AvailableMinor: report.Total.AvailableMinor + available,
		}
	}
	return report, nil
}

func requireSize(rows int) error {
	if rows > maxRows {
		return apperr.Rule("report_too_large", "The report has more than 10,000 rows. Please choose one project.")
	}
	return nil
}

// Overdue returns the late documents that the caller may read.
func (s *Service) Overdue(ctx context.Context, scope database.Scope, projectID *uuid.UUID) (report openapi.OverdueReport, err error) {
	err = s.run(ctx, scope, func(ctx context.Context, _ pgx.Tx, queries *store.Queries, actor authorization.Actor) error {
		report, err = overdue(ctx, queries, actor, projectID, maxItemsPerGroup)
		return err
	})
	return report, err
}

func overdue(ctx context.Context, queries *store.Queries, actor authorization.Actor, projectID *uuid.UUID, limit int32) (report openapi.OverdueReport, err error) {
	section := func(rule string, allowed bool) (*openapi.OverdueSection, error) {
		if !allowed {
			return nil, nil
		}
		rows, err := late(ctx, queries, actor, rule, projectID, limit)
		return toSection(rows), err
	}
	requisitions, orders := actor.Can(authorization.RequisitionRead), actor.Can(authorization.PORead)
	if report.Approvals, err = section(ruleApproval, requisitions || orders); err != nil {
		return report, err
	}
	if report.Requests, err = section(ruleRequest, requisitions); err != nil {
		return report, err
	}
	report.Deliveries, err = section(ruleDelivery, orders)
	return report, err
}

func toSection(rows []store.OverdueRowsRow) *openapi.OverdueSection {
	section := openapi.OverdueSection{Items: make([]openapi.OverdueItem, len(rows))}
	for i, r := range rows {
		item := openapi.OverdueItem{
			SubjectType: openapi.SubjectType(r.SubjectType), SubjectId: r.SubjectID, OrderNumber: r.OrderNumber,
			ProjectId: r.ProjectID, ProjectCode: r.ProjectCode, DueDate: openapi_types.Date{Time: r.DueDate}, DaysLate: int(r.DaysLate),
		}
		if r.RequisitionNumber != nil {
			item.RequisitionNumber = *r.RequisitionNumber
		}
		section.Items[i], section.Total = item, int(r.Total)
	}
	return &section
}
