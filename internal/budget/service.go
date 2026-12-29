// Package budget controls how much each project may spend per cost category. Services in
// this and later modules return the API contract's types, so a repeated request replays
// exactly what the client saw the first time.
package budget

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/budget/store"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/project"
)

const uniqueConstraint = "budgets_one_per_category"

// Service implements the use cases of this module.
type Service struct {
	guard    *authorization.Guard
	projects project.Directory
}

// NewService returns a Service.
func NewService(guard *authorization.Guard) *Service { return &Service{guard: guard} }

// List returns one page of the budgets the caller may see.
func (s *Service) List(ctx context.Context, scope database.Scope, projectID *uuid.UUID, page pagination.Page) (budgets []openapi.Budget, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.BudgetRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		rows, err := store.New(tx).ListBudgets(ctx, store.ListBudgetsParams{
			OrganizationID: scope.OrganizationID, ProjectID: projectID, AssignedTo: actor.AssignedTo(authorization.BudgetRead),
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list budgets: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(b store.ListBudgetsRow) (time.Time, uuid.UUID) { return b.CreatedAt, b.ID })
		budgets = views(rows, toBudget)
		return err
	})
	return budgets, next, err
}

// Create adds an empty budget. Money arrives through an approved adjustment.
func (s *Service) Create(ctx context.Context, scope database.Scope, projectID, categoryID uuid.UUID) (created openapi.Budget, err error) {
	id, err := uuid.NewV7()
	if err != nil {
		return created, fmt.Errorf("create budget ID: %w", err)
	}
	err = s.guard.Do(ctx, scope, authorization.BudgetCreate, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		if err := s.projects.RequireActive(ctx, tx, scope.OrganizationID, projectID, nil); err != nil {
			return err
		}
		if err := s.projects.RequireCategory(ctx, tx, scope.OrganizationID, categoryID); err != nil {
			return err
		}
		err := store.New(tx).InsertBudget(ctx, store.InsertBudgetParams{
			ID: id, OrganizationID: scope.OrganizationID, ProjectID: projectID, CostCategoryID: categoryID,
		})
		if database.IsUniqueViolation(err, uniqueConstraint) {
			return apperr.Conflict("duplicate", "This project already has a budget for the cost category.")
		}
		if err != nil {
			return fmt.Errorf("create budget: %w", err)
		}
		created = toBudget(store.ListBudgetsRow{ID: id, ProjectID: projectID, CostCategoryID: categoryID})
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "budget.create",
			EntityType: "budget", EntityID: id,
			After: map[string]any{"project_id": projectID, "cost_category_id": categoryID},
		})
	})
	return created, err
}

// Movements returns one page of a budget's ledger.
func (s *Service) Movements(ctx context.Context, scope database.Scope, budgetID uuid.UUID, page pagination.Page) (movements []openapi.BudgetMovement, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.BudgetRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		if err := requireVisible(ctx, tx, actor, authorization.BudgetRead, budgetID); err != nil {
			return err
		}
		rows, err := store.New(tx).ListMovements(ctx, store.ListMovementsParams{
			OrganizationID: scope.OrganizationID, BudgetID: budgetID,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list budget movements: %w", err)
		}
		rows, next, err = pagination.Cut(page, rows, func(m store.ListMovementsRow) (time.Time, uuid.UUID) { return m.CreatedAt, m.ID })
		movements = views(rows, toMovement)
		return err
	})
	return movements, next, err
}

// requireVisible refuses budgets outside the reach of the actor's permission.
func requireVisible(ctx context.Context, tx pgx.Tx, actor authorization.Actor, permission authorization.Permission, budgetID uuid.UUID) error {
	rows, err := store.New(tx).ListBudgets(ctx, store.ListBudgetsParams{
		OrganizationID: actor.OrganizationID, ID: &budgetID, AssignedTo: actor.AssignedTo(permission), RowLimit: 1,
	})
	if err != nil {
		return fmt.Errorf("check budget: %w", err)
	}
	if len(rows) == 0 {
		return apperr.NotFound()
	}
	return nil
}

func views[Row, View any](rows []Row, convert func(Row) View) []View {
	converted := make([]View, len(rows))
	for i, row := range rows {
		converted[i] = convert(row)
	}
	return converted
}

func toBudget(b store.ListBudgetsRow) openapi.Budget {
	return openapi.Budget{
		Id: b.ID, ProjectId: b.ProjectID, CostCategoryId: b.CostCategoryID, Currency: openapi.AED,
		AllocatedMinor: b.AllocatedMinor, ReservedMinor: b.ReservedMinor,
		CommittedMinor: b.CommittedMinor, SpentMinor: b.SpentMinor,
		AvailableMinor: b.AllocatedMinor - b.ReservedMinor - b.CommittedMinor - b.SpentMinor,
	}
}

func toMovement(m store.ListMovementsRow) openapi.BudgetMovement {
	return openapi.BudgetMovement{
		Id: m.ID, MovementType: openapi.BudgetMovementMovementType(m.MovementType),
		SourceType: openapi.BudgetMovementSourceType(m.SourceType), SourceId: m.SourceID,
		AllocatedDelta: m.AllocatedDelta, ReservedDelta: m.ReservedDelta,
		CommittedDelta: m.CommittedDelta, SpentDelta: m.SpentDelta,
		Actor: openapi.UserRef{Id: m.ActorID, DisplayName: m.ActorName}, CreatedAt: m.CreatedAt,
	}
}
