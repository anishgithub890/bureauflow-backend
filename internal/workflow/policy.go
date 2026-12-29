package workflow

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/workflow/store"
)

const (
	maxSteps = 10 // also the limit in the API contract

	versionConstraint = "workflow_versions_organization_id_workflow_id_version_key"
)

// Defaults gives a new organization its approval policies. Migration 3 added the same ones
// to organizations that existed before.
type Defaults struct{}

// SeedTenant implements organization.TenantSeeder.
func (Defaults) SeedTenant(ctx context.Context, tx pgx.Tx, scope database.Scope) error {
	policies := map[openapi.SubjectType]openapi.WorkflowStep{
		openapi.SubjectTypeREQUISITION:   {Name: "Project approval", Role: openapi.RoleKey(authorization.ProjectManager)},
		openapi.SubjectTypePURCHASEORDER: {Name: "Finance approval", Role: openapi.RoleKey(authorization.FinanceApprover)},
	}
	queries := store.New(tx)
	for subject, step := range policies {
		id, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create workflow ID: %w", err)
		}
		err = queries.InsertWorkflow(ctx, store.InsertWorkflowParams{
			ID: id, OrganizationID: scope.OrganizationID, SubjectType: string(subject),
		})
		if err != nil {
			return fmt.Errorf("create workflow: %w", err)
		}
		if err := publish(ctx, queries, scope, id, 1, []openapi.WorkflowStep{step}); err != nil {
			return err
		}
	}
	return nil
}

// Policies lists the current policy of each document type.
func (s *Service) Policies(ctx context.Context, scope database.Scope) (policies []openapi.Workflow, err error) {
	err = s.guard.Do(ctx, scope, authorization.WorkflowManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		policies, err = loadPolicies(ctx, store.New(tx), scope.OrganizationID)
		return err
	})
	return policies, err
}

// Publish replaces a policy for later submissions. Running approvals keep their version.
func (s *Service) Publish(ctx context.Context, scope database.Scope, workflowID uuid.UUID, steps []openapi.WorkflowStep) (published openapi.Workflow, err error) {
	steps, err = checkSteps(steps)
	if err != nil {
		return published, err
	}
	err = s.guard.Do(ctx, scope, authorization.WorkflowManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		queries := store.New(tx)
		before, err := findPolicy(ctx, queries, scope.OrganizationID, workflowID)
		if err != nil {
			return err
		}
		if err := publish(ctx, queries, scope, workflowID, before.Version+1, steps); err != nil {
			return err
		}
		if published, err = findPolicy(ctx, queries, scope.OrganizationID, workflowID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "workflow.publish",
			EntityType: "workflow", EntityID: workflowID,
			Before: map[string]any{"version": before.Version, "steps": before.Steps},
			After:  map[string]any{"version": published.Version, "steps": published.Steps},
		})
	})
	return published, err
}

func checkSteps(steps []openapi.WorkflowStep) ([]openapi.WorkflowStep, error) {
	catalogue := authorization.Catalogue()
	checked := make([]openapi.WorkflowStep, len(steps))
	for i, step := range steps {
		field := fmt.Sprintf("steps.%d", i)
		name, err := apperr.RequiredText(field+".name", step.Name)
		if err != nil {
			return nil, err
		}
		if _, ok := catalogue[authorization.Role(step.Role)][authorization.ApprovalDecide]; !ok {
			return nil, apperr.Invalid(apperr.Field{Field: field + ".role", Message: "this role cannot approve"})
		}
		checked[i] = openapi.WorkflowStep{Name: name, Role: step.Role}
	}
	return checked, nil
}

func publish(ctx context.Context, queries *store.Queries, scope database.Scope, workflowID uuid.UUID, version int, steps []openapi.WorkflowStep) error {
	versionID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create version ID: %w", err)
	}
	err = queries.InsertVersion(ctx, store.InsertVersionParams{
		ID: versionID, OrganizationID: scope.OrganizationID, WorkflowID: workflowID,
		Version: int32(version), CreatedBy: scope.UserID, //nolint:gosec // versions count up from 1
	})
	if database.IsUniqueViolation(err, versionConstraint) {
		return apperr.Conflict("stale_version", "Someone else changed this policy at the same time. Reload it and try again.")
	}
	if err != nil {
		return fmt.Errorf("create policy version: %w", err)
	}
	for i, step := range steps {
		stepID, err := uuid.NewV7()
		if err != nil {
			return fmt.Errorf("create step ID: %w", err)
		}
		err = queries.InsertStep(ctx, store.InsertStepParams{
			ID: stepID, WorkflowVersionID: versionID, Position: int16(i + 1), //nolint:gosec // at most maxSteps
			Name: step.Name, OrganizationID: scope.OrganizationID, RoleKey: string(step.Role),
		})
		if err != nil {
			return fmt.Errorf("create policy step: %w", err)
		}
	}
	err = queries.PublishVersion(ctx, store.PublishVersionParams{OrganizationID: scope.OrganizationID, ID: versionID})
	if err != nil {
		return fmt.Errorf("publish policy: %w", err)
	}
	return nil
}

func findPolicy(ctx context.Context, queries *store.Queries, organizationID, workflowID uuid.UUID) (openapi.Workflow, error) {
	policies, err := loadPolicies(ctx, queries, organizationID)
	if err != nil {
		return openapi.Workflow{}, err
	}
	i := slices.IndexFunc(policies, func(p openapi.Workflow) bool { return p.Id == workflowID })
	if i < 0 {
		return openapi.Workflow{}, apperr.NotFound()
	}
	return policies[i], nil
}

func loadPolicies(ctx context.Context, queries *store.Queries, organizationID uuid.UUID) ([]openapi.Workflow, error) {
	versions, err := queries.CurrentVersions(ctx, organizationID)
	if err != nil {
		return nil, fmt.Errorf("load policies: %w", err)
	}
	ids := make([]uuid.UUID, len(versions))
	for i, version := range versions {
		ids[i] = version.VersionID
	}
	rows, err := queries.StepsOf(ctx, store.StepsOfParams{OrganizationID: organizationID, VersionIds: ids})
	if err != nil {
		return nil, fmt.Errorf("load policy steps: %w", err)
	}
	steps := make(map[uuid.UUID][]openapi.WorkflowStep, len(versions))
	for _, row := range rows {
		steps[row.WorkflowVersionID] = append(steps[row.WorkflowVersionID],
			openapi.WorkflowStep{Name: row.Name, Role: openapi.RoleKey(row.RoleKey)})
	}
	policies := make([]openapi.Workflow, len(versions))
	for i, version := range versions {
		policies[i] = openapi.Workflow{
			Id: version.WorkflowID, SubjectType: openapi.SubjectType(version.SubjectType),
			Version: int(version.Version), Steps: steps[version.VersionID],
		}
	}
	slices.SortFunc(policies, func(a, b openapi.Workflow) int { return strings.Compare(string(a.SubjectType), string(b.SubjectType)) })
	return policies, nil
}
