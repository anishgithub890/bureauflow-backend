// Package requisition manages purchase requests from draft to approval.
package requisition

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/budget"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/money"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/project"
	"bureauflow/internal/requisition/store"
	"bureauflow/internal/workflow"
)

const (
	stateDraft     = "DRAFT"
	stateInReview  = "IN_REVIEW"
	stateApproved  = "APPROVED"
	stateOrdered   = "ORDERED"
	stateRejected  = "REJECTED"
	stateCancelled = "CANCELLED"
)

// Service implements the use cases of this module.
type Service struct {
	guard     *authorization.Guard
	projects  project.Directory
	ledger    budget.Ledger
	approvals workflow.Engine
	orders    OrderGuard
}

// NewService returns a Service.
func NewService(guard *authorization.Guard, orders OrderGuard) *Service {
	return &Service{guard: guard, orders: orders}
}

// Filter narrows a list. Nil fields match everything.
type Filter struct {
	State     *openapi.RequisitionState
	ProjectID *uuid.UUID
	Search    *string // part of the number or justification
}

// List returns one page of the requisitions the caller may see.
func (s *Service) List(ctx context.Context, scope database.Scope, filter Filter, page pagination.Page) (list []openapi.RequisitionSummary, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.RequisitionRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		params := visibleTo(actor)
		params.State, params.ProjectID, params.Search = (*string)(filter.State), filter.ProjectID, filter.Search
		params.BeforeTime, params.BeforeID, params.RowLimit = page.BeforeTime, page.BeforeID, page.RowLimit()
		rows, err := store.New(tx).ListRequisitions(ctx, params)
		if err != nil {
			return fmt.Errorf("list requisitions: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(r store.ListRequisitionsRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
		list = make([]openapi.RequisitionSummary, len(rows))
		for i, row := range rows {
			list[i] = toSummary(row)
		}
		return err
	})
	return list, next, err
}

// visibleTo turns the reach of requisition.read into a filter. Everyone with the
// permission sees their own requisitions; wider reaches add more.
func visibleTo(actor authorization.Actor) store.ListRequisitionsParams {
	params := store.ListRequisitionsParams{OrganizationID: actor.OrganizationID}
	assignedTo := actor.AssignedTo(authorization.RequisitionRead)
	if assignedTo == nil {
		return params
	}
	params.Owner = &actor.UserID
	if !actor.OwnOnly(authorization.RequisitionRead) {
		params.AssignedTo = assignedTo
	}
	return params
}

// Get returns one requisition with its lines and approvals.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (view openapi.Requisition, err error) {
	err = s.guard.Do(ctx, scope, authorization.RequisitionRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		view, err = s.load(ctx, tx, actor, id)
		return err
	})
	return view, err
}

// Create saves a draft in a project the caller is assigned to.
func (s *Service) Create(ctx context.Context, scope database.Scope, input openapi.RequisitionInput) (view openapi.Requisition, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return view, fmt.Errorf("create requisition ID: %w", err)
	}
	justification, err := apperr.RequiredText("justification", input.Justification)
	if err != nil {
		return view, err
	}
	lines, totals, err := calculate(input.Lines)
	if err != nil {
		return view, err
	}
	err = s.guard.Do(ctx, scope, authorization.RequisitionCreate, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		if err := s.checkReferences(ctx, tx, actor, input.ProjectId, input.CostCategoryId, input.SiteId); err != nil {
			return err
		}
		err := store.New(tx).InsertRequisition(ctx, store.InsertRequisitionParams{
			ID: id, OrganizationID: scope.OrganizationID, ProjectID: input.ProjectId, SiteID: input.SiteId,
			CostCategoryID: input.CostCategoryId, RequesterID: scope.UserID,
			RequiredDate: input.RequiredDate.Time, Justification: justification,
			NetMinor: totals.Net, TaxMinor: totals.Tax, GrossMinor: totals.Gross,
		})
		if err != nil {
			return fmt.Errorf("create requisition: %w", err)
		}
		if err := insertLines(ctx, tx, scope.OrganizationID, id, lines); err != nil {
			return err
		}
		after := map[string]any{"project_id": input.ProjectId, "gross_minor": totals.Gross, "lines": len(lines)}
		if err := record(ctx, tx, scope, "requisition.create", id, after); err != nil {
			return err
		}
		view, err = s.load(ctx, tx, actor, id)
		return err
	})
	return view, err
}

// Update edits a draft. Fields that were not sent keep their value.
func (s *Service) Update(ctx context.Context, scope database.Scope, id uuid.UUID, patch openapi.RequisitionPatch) (view openapi.Requisition, err error) {
	err = s.guard.Do(ctx, scope, authorization.RequisitionCreate, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		current, err := s.lockOwn(ctx, tx, actor, id)
		if err != nil {
			return err
		}
		if err := requireDraft(current, patch.Version); err != nil {
			return err
		}
		merged, err := merge(scope.OrganizationID, current, patch)
		if err != nil {
			return err
		}
		if err := s.checkReferences(ctx, tx, actor, merged.ProjectID, merged.CostCategoryID, merged.SiteID); err != nil {
			return err
		}
		if patch.Lines != nil {
			if err := replaceLines(ctx, tx, &merged, *patch.Lines); err != nil {
				return err
			}
		}
		if err := store.New(tx).UpdateDraft(ctx, merged); err != nil {
			return fmt.Errorf("update requisition: %w", err)
		}
		if err := record(ctx, tx, scope, "requisition.update", id, map[string]any{"gross_minor": merged.GrossMinor}); err != nil {
			return err
		}
		view, err = s.load(ctx, tx, actor, id)
		return err
	})
	return view, err
}

func merge(organizationID uuid.UUID, current store.LockRequisitionRow, patch openapi.RequisitionPatch) (store.UpdateDraftParams, error) {
	merged := store.UpdateDraftParams{
		ProjectID: current.ProjectID, SiteID: current.SiteID, CostCategoryID: current.CostCategoryID,
		OrganizationID: organizationID, RequiredDate: current.RequiredDate, Justification: current.Justification,
		NetMinor: current.NetMinor, TaxMinor: current.TaxMinor, GrossMinor: current.GrossMinor, ID: current.ID,
	}
	if patch.ProjectId != nil {
		merged.ProjectID = *patch.ProjectId
	}
	if patch.CostCategoryId != nil {
		merged.CostCategoryID = *patch.CostCategoryId
	}
	if patch.RequiredDate != nil {
		merged.RequiredDate = patch.RequiredDate.Time
	}
	if patch.SiteId.IsSpecified() {
		merged.SiteID = nil
		if siteID, err := patch.SiteId.Get(); err == nil { // the only error is null
			merged.SiteID = &siteID
		}
	}
	if patch.Justification != nil {
		justification, err := apperr.RequiredText("justification", *patch.Justification)
		if err != nil {
			return merged, err
		}
		merged.Justification = justification
	}
	return merged, nil
}

// checkReferences requires the caller's own assignment, even if they can see all projects.
func (s *Service) checkReferences(ctx context.Context, tx pgx.Tx, actor authorization.Actor, projectID, categoryID uuid.UUID, siteID *uuid.UUID) error {
	if err := s.projects.RequireActive(ctx, tx, actor.OrganizationID, projectID, &actor.MembershipID); err != nil {
		return err
	}
	if err := s.projects.RequireCategory(ctx, tx, actor.OrganizationID, categoryID); err != nil {
		return err
	}
	if siteID == nil {
		return nil
	}
	return s.projects.RequireSite(ctx, tx, actor.OrganizationID, projectID, *siteID)
}

// lockOwn locks a requisition that only its requester may change. Others get 403 if they
// can see it and 404 if they cannot.
func (s *Service) lockOwn(ctx context.Context, tx pgx.Tx, actor authorization.Actor, id uuid.UUID) (store.LockRequisitionRow, error) {
	row, err := lock(ctx, tx, actor.OrganizationID, id)
	if err != nil {
		return row, err
	}
	if row.RequesterID == actor.UserID {
		return row, nil
	}
	if _, err := find(ctx, tx, actor, id); err != nil {
		return row, err
	}
	return row, errNotRequester()
}

func errNotRequester() error { return apperr.Forbidden("Only the requester can do this.") }

func lock(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (store.LockRequisitionRow, error) {
	row, err := store.New(tx).LockRequisition(ctx, store.LockRequisitionParams{OrganizationID: organizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, apperr.NotFound()
	}
	if err != nil {
		return row, fmt.Errorf("lock requisition: %w", err)
	}
	return row, nil
}

func requireDraft(row store.LockRequisitionRow, version int) error {
	if row.State != stateDraft {
		return apperr.Conflict("invalid_state", "This requisition has already been submitted or cancelled.")
	}
	if int(row.Version) != version {
		return apperr.Conflict("stale_version", "This requisition has changed since you loaded it. Reload it and try again.")
	}
	return nil
}

func replaceLines(ctx context.Context, tx pgx.Tx, merged *store.UpdateDraftParams, inputs []openapi.RequisitionLineInput) error {
	lines, totals, err := calculate(inputs)
	if err != nil {
		return err
	}
	merged.NetMinor, merged.TaxMinor, merged.GrossMinor = totals.Net, totals.Tax, totals.Gross
	err = store.New(tx).DeleteLines(ctx, store.DeleteLinesParams{OrganizationID: merged.OrganizationID, RequisitionID: merged.ID})
	if err != nil {
		return fmt.Errorf("remove lines: %w", err)
	}
	return insertLines(ctx, tx, merged.OrganizationID, merged.ID, lines)
}

func insertLines(ctx context.Context, tx pgx.Tx, organizationID, requisitionID uuid.UUID, lines []store.InsertLineParams) error {
	queries := store.New(tx)
	for _, line := range lines {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create line ID: %w", err)
		}
		line.ID, line.OrganizationID, line.RequisitionID = id, organizationID, requisitionID
		if err := queries.InsertLine(ctx, line); err != nil {
			return fmt.Errorf("add line %d: %w", line.Position, err)
		}
	}
	return nil
}

func find(ctx context.Context, tx pgx.Tx, actor authorization.Actor, id uuid.UUID) (store.ListRequisitionsRow, error) {
	params := visibleTo(actor)
	params.ID, params.RowLimit = &id, 1
	rows, err := store.New(tx).ListRequisitions(ctx, params)
	if err != nil {
		return store.ListRequisitionsRow{}, fmt.Errorf("load requisition: %w", err)
	}
	if len(rows) == 0 {
		return store.ListRequisitionsRow{}, apperr.NotFound()
	}
	return rows[0], nil
}

func (s *Service) load(ctx context.Context, tx pgx.Tx, actor authorization.Actor, id uuid.UUID) (openapi.Requisition, error) {
	row, err := find(ctx, tx, actor, id)
	if err != nil {
		return openapi.Requisition{}, err
	}
	lines, err := store.New(tx).LinesOf(ctx, store.LinesOfParams{OrganizationID: actor.OrganizationID, RequisitionID: id})
	if err != nil {
		return openapi.Requisition{}, fmt.Errorf("load lines: %w", err)
	}
	history, err := s.approvals.History(ctx, tx, actor.OrganizationID, openapi.SubjectTypeREQUISITION, id)
	if err != nil {
		return openapi.Requisition{}, err
	}
	return toRequisition(row, lines, history), nil
}

func record(ctx context.Context, tx pgx.Tx, scope database.Scope, action string, id uuid.UUID, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: action,
		EntityType: "requisition", EntityID: id, After: after,
	})
}

func toSummary(r store.ListRequisitionsRow) openapi.RequisitionSummary {
	return openapi.RequisitionSummary{
		Id: r.ID, Number: r.Number, State: openapi.RequisitionState(r.State), ProjectId: r.ProjectID, SiteId: r.SiteID,
		CostCategoryId: r.CostCategoryID, Requester: openapi.UserRef{Id: r.RequesterID, DisplayName: r.RequesterName},
		RequiredDate: openapi_types.Date{Time: r.RequiredDate}, Currency: openapi.AED, GrossMinor: r.GrossMinor,
		Version: int(r.Version), CreatedAt: r.CreatedAt, SubmittedAt: r.SubmittedAt,
	}
}

func toRequisition(r store.ListRequisitionsRow, rows []store.LinesOfRow, history []openapi.ApprovalTask) openapi.Requisition {
	lines := make([]openapi.RequisitionLine, len(rows))
	for i, line := range rows {
		lines[i] = openapi.RequisitionLine{
			Id: line.ID, Position: int(line.Position), Description: line.Description, Unit: line.Unit,
			Quantity: line.Quantity, UnitPriceMinor: line.UnitPriceMinor, TaxRateBps: int(line.TaxRateBps),
			NetMinor: line.NetMinor, TaxMinor: line.TaxMinor, GrossMinor: line.GrossMinor,
		}
	}
	return openapi.Requisition{
		Id: r.ID, Number: r.Number, State: openapi.RequisitionState(r.State), ProjectId: r.ProjectID, SiteId: r.SiteID,
		CostCategoryId: r.CostCategoryID, Requester: openapi.UserRef{Id: r.RequesterID, DisplayName: r.RequesterName},
		RequiredDate: openapi_types.Date{Time: r.RequiredDate}, Currency: openapi.AED,
		Justification: r.Justification, NetMinor: r.NetMinor, TaxMinor: r.TaxMinor, GrossMinor: r.GrossMinor,
		Version: int(r.Version), CreatedAt: r.CreatedAt, SubmittedAt: r.SubmittedAt, Lines: lines, Approvals: history,
	}
}

// sum adds up stored lines.
func sum(lines []store.LinesOfRow) (total money.Totals, err error) {
	for _, line := range lines {
		total, err = total.Add(money.Totals{Net: line.NetMinor, Tax: line.TaxMinor, Gross: line.GrossMinor})
		if err != nil {
			return total, fmt.Errorf("add up lines: %w", err)
		}
	}
	return total, nil
}
