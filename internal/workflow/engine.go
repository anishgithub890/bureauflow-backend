// Package workflow runs approval policies: ordered steps, each decided by one member who
// holds the step's role. See ADR 0008.
package workflow

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/workflow/store"
)

const (
	statePending   = "PENDING"
	stateApproved  = "APPROVED"
	stateRejected  = "REJECTED"
	stateCancelled = "CANCELLED"

	maxHistory = 100 // an order can be rejected and submitted again
)

// Subject is a document that needs approval.
type Subject struct {
	Type      openapi.SubjectType
	ID        uuid.UUID
	ProjectID uuid.UUID
	// Excluded users may never approve this document, whatever roles they hold.
	Excluded []uuid.UUID
}

// Engine starts and cancels approvals inside another module's transaction. The caller has
// already locked the subject.
type Engine struct{}

// Start opens the first step of the current policy. Every step must have someone who can
// decide it; a missing approver is an error, never an automatic approval.
func (Engine) Start(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, subject Subject) error {
	queries := store.New(tx)
	versionID, steps, err := currentPolicy(ctx, queries, organizationID, subject.Type)
	if err != nil {
		return err
	}
	var first []uuid.UUID
	for i, step := range steps {
		approvers, err := eligible(ctx, queries, organizationID, subject, step)
		if err != nil {
			return err
		}
		if i == 0 {
			first = approvers
		}
	}
	instanceID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create workflow ID: %w", err)
	}
	requisitionID, orderID := columns(subject.Type, subject.ID)
	err = queries.InsertInstance(ctx, store.InsertInstanceParams{
		ID: instanceID, OrganizationID: organizationID, WorkflowVersionID: versionID,
		RequisitionID: requisitionID, PurchaseOrderID: orderID,
	})
	if err != nil {
		return fmt.Errorf("start workflow: %w", err)
	}
	return openTask(ctx, queries, organizationID, instanceID, steps[0].ID, first)
}

// Cancel stops an approval that is still running. It does nothing if none is.
func (Engine) Cancel(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, subject openapi.SubjectType, id uuid.UUID) error {
	queries := store.New(tx)
	requisitionID, orderID := columns(subject, id)
	instance, err := queries.LockActiveInstance(ctx, store.LockActiveInstanceParams{
		OrganizationID: organizationID, RequisitionID: requisitionID, PurchaseOrderID: orderID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("lock workflow: %w", err)
	}
	err = queries.CancelPendingTask(ctx, store.CancelPendingTaskParams{
		OrganizationID: organizationID, WorkflowInstanceID: instance.ID,
	})
	if err != nil {
		return fmt.Errorf("cancel task: %w", err)
	}
	return finish(ctx, queries, organizationID, instance.ID, stateCancelled)
}

// History returns the tasks of a document, oldest first.
func (Engine) History(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, subject openapi.SubjectType, id uuid.UUID) ([]openapi.ApprovalTask, error) {
	requisitionID, orderID := columns(subject, id)
	tasks, err := loadTasks(ctx, store.New(tx), store.ListTasksParams{
		OrganizationID: organizationID, RequisitionID: requisitionID, PurchaseOrderID: orderID, RowLimit: maxHistory,
	})
	if err != nil {
		return nil, err
	}
	slices.Reverse(tasks)
	return tasks, nil
}

// columns names a document the way the tables do: one column per type, the other empty.
func columns(subject openapi.SubjectType, id uuid.UUID) (requisitionID, orderID *uuid.UUID) {
	if subject == openapi.SubjectTypePURCHASEORDER {
		return nil, &id
	}
	return &id, nil
}

func currentPolicy(ctx context.Context, queries *store.Queries, organizationID uuid.UUID, subject openapi.SubjectType) (uuid.UUID, []store.StepsOfRow, error) {
	versions, err := queries.CurrentVersions(ctx, organizationID)
	if err != nil {
		return uuid.Nil, nil, fmt.Errorf("load policies: %w", err)
	}
	i := slices.IndexFunc(versions, func(v store.CurrentVersionsRow) bool { return v.SubjectType == string(subject) })
	if i < 0 {
		return uuid.Nil, nil, fmt.Errorf("organization has no approval policy for %s", subject)
	}
	steps, err := stepsOf(ctx, queries, organizationID, versions[i].VersionID)
	return versions[i].VersionID, steps, err
}

func stepsOf(ctx context.Context, queries *store.Queries, organizationID, versionID uuid.UUID) ([]store.StepsOfRow, error) {
	steps, err := queries.StepsOf(ctx, store.StepsOfParams{OrganizationID: organizationID, VersionIds: []uuid.UUID{versionID}})
	if err != nil {
		return nil, fmt.Errorf("load policy steps: %w", err)
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("policy version %s has no steps", versionID)
	}
	return steps, nil
}

// eligible lists the memberships that may decide a step now, and refuses an empty list.
func eligible(ctx context.Context, queries *store.Queries, organizationID uuid.UUID, subject Subject, step store.StepsOfRow) ([]uuid.UUID, error) {
	approvers, err := queries.EligibleApprovers(ctx, store.EligibleApproversParams{
		OrganizationID: organizationID, RoleID: step.RoleID, ExcludedUsers: subject.Excluded, ProjectID: subject.ProjectID,
	})
	if err != nil {
		return nil, fmt.Errorf("find approvers: %w", err)
	}
	if len(approvers) == 0 {
		return nil, apperr.Rule("no_eligible_approver",
			fmt.Sprintf("Nobody else can approve the step %q. It needs a member with the role %s who has access to the project.", step.Name, step.RoleKey))
	}
	return approvers, nil
}

func openTask(ctx context.Context, queries *store.Queries, organizationID, instanceID, stepID uuid.UUID, approvers []uuid.UUID) error {
	taskID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create task ID: %w", err)
	}
	err = queries.InsertTask(ctx, store.InsertTaskParams{
		ID: taskID, OrganizationID: organizationID, WorkflowInstanceID: instanceID, WorkflowStepID: stepID,
	})
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}
	return insertCandidates(ctx, queries, organizationID, taskID, approvers)
}

func insertCandidates(ctx context.Context, queries *store.Queries, organizationID, taskID uuid.UUID, approvers []uuid.UUID) error {
	err := queries.InsertCandidates(ctx, store.InsertCandidatesParams{
		OrganizationID: organizationID, ApprovalTaskID: taskID, MembershipIds: approvers,
	})
	if err != nil {
		return fmt.Errorf("store candidates: %w", err)
	}
	return nil
}

func finish(ctx context.Context, queries *store.Queries, organizationID, instanceID uuid.UUID, state string) error {
	err := queries.FinishInstance(ctx, store.FinishInstanceParams{State: state, OrganizationID: organizationID, ID: instanceID})
	if err != nil {
		return fmt.Errorf("finish workflow: %w", err)
	}
	return nil
}

// loadTasks returns tasks, newest first, with their candidates.
func loadTasks(ctx context.Context, queries *store.Queries, filter store.ListTasksParams) ([]openapi.ApprovalTask, error) {
	rows, err := queries.ListTasks(ctx, filter)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	candidates, err := queries.CandidatesOf(ctx, store.CandidatesOfParams{OrganizationID: filter.OrganizationID, TaskIds: ids})
	if err != nil {
		return nil, fmt.Errorf("list candidates: %w", err)
	}
	byTask := make(map[uuid.UUID][]openapi.UserRef, len(rows))
	for _, c := range candidates {
		byTask[c.ApprovalTaskID] = append(byTask[c.ApprovalTaskID], openapi.UserRef{Id: c.UserID, DisplayName: c.DisplayName})
	}
	tasks := make([]openapi.ApprovalTask, len(rows))
	for i, row := range rows {
		tasks[i] = toTask(row, byTask[row.ID])
	}
	return tasks, nil
}

// subjectOf reads what columns wrote. The database guarantees that exactly one is set.
func subjectOf(requisitionID, orderID *uuid.UUID) (openapi.SubjectType, uuid.UUID) {
	if orderID != nil {
		return openapi.SubjectTypePURCHASEORDER, *orderID
	}
	return openapi.SubjectTypeREQUISITION, *requisitionID
}

func toTask(row store.ListTasksRow, candidates []openapi.UserRef) openapi.ApprovalTask {
	subject, id := subjectOf(row.RequisitionID, row.PurchaseOrderID)
	number := row.RequisitionNumber
	if subject == openapi.SubjectTypePURCHASEORDER {
		number = row.OrderNumber
	}
	task := openapi.ApprovalTask{
		Id: row.ID, SubjectType: subject, SubjectId: id, SubjectNumber: number, RequisitionNumber: row.RequisitionNumber,
		GrossMinor: &row.GrossMinor, StepName: row.StepName, State: openapi.ApprovalTaskState(row.State),
		Candidates: &candidates, Reason: row.Reason, CreatedAt: row.CreatedAt, DecidedAt: row.DecidedAt,
	}
	if row.ActorID != nil && row.ActorName != nil {
		task.DecidedBy = &openapi.UserRef{Id: *row.ActorID, DisplayName: *row.ActorName}
	}
	return task
}
