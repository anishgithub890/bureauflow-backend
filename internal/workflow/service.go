package workflow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/idempotency"
	"bureauflow/internal/platform/outbox"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/project"
	"bureauflow/internal/workflow/store"
)

// SubjectHandler lets the module that owns a document react to its approval.
type SubjectHandler interface {
	// LockSubject locks the document and describes it, or returns a not-found error.
	LockSubject(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (Subject, error)
	OnApproved(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID) error
	OnRejected(ctx context.Context, tx pgx.Tx, scope database.Scope, id uuid.UUID, reason string) error
}

// Service implements the use cases of this module.
type Service struct {
	guard    *authorization.Guard
	projects project.Directory
	subjects map[openapi.SubjectType]SubjectHandler
}

// NewService returns a Service. It needs a handler for every type of subject.
func NewService(guard *authorization.Guard, subjects map[openapi.SubjectType]SubjectHandler) *Service {
	return &Service{guard: guard, subjects: subjects}
}

// Inbox returns one page of the tasks the caller is or was a candidate for.
func (s *Service) Inbox(ctx context.Context, scope database.Scope, state *openapi.ApprovalTaskState, page pagination.Page) (tasks []openapi.ApprovalTask, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.ApprovalDecide, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		rows, err := loadTasks(ctx, store.New(tx), store.ListTasksParams{
			OrganizationID: scope.OrganizationID, Candidate: &actor.MembershipID, State: (*string)(state),
			AssignedTo: actor.AssignedTo(authorization.ApprovalDecide),
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return err
		}
		tasks, next, err = pagination.Cut(page, rows, func(t openapi.ApprovalTask) (time.Time, uuid.UUID) { return t.CreatedAt, t.Id })
		return err
	})
	return tasks, next, err
}

// Approve completes a step. The last step approves the document.
func (s *Service) Approve(ctx context.Context, scope database.Scope, key string, taskID uuid.UUID, reason *string) (openapi.ApprovalTask, error) {
	return s.decide(ctx, scope, key, decision{taskID: taskID, state: stateApproved, reason: reason})
}

// Reject ends the approval and rejects the document.
func (s *Service) Reject(ctx context.Context, scope database.Scope, key string, taskID uuid.UUID, reason string) (openapi.ApprovalTask, error) {
	reason, err := apperr.RequiredText("reason", reason)
	if err != nil {
		return openapi.ApprovalTask{}, err
	}
	return s.decide(ctx, scope, key, decision{taskID: taskID, state: stateRejected, reason: &reason})
}

type decision struct {
	taskID uuid.UUID
	state  string
	reason *string
}

func (s *Service) decide(ctx context.Context, scope database.Scope, key string, d decision) (task openapi.ApprovalTask, err error) {
	request := idempotency.Request{
		Scope: scope, Operation: "approval_task." + d.state, Key: key, Content: []any{d.taskID, d.reason},
	}
	err = s.guard.Do(ctx, scope, authorization.ApprovalDecide, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		task, err = idempotency.Do(ctx, tx, request, func() (openapi.ApprovalTask, error) {
			open, err := s.lock(ctx, tx, scope.OrganizationID, d.taskID)
			if err != nil {
				return openapi.ApprovalTask{}, err
			}
			if err := s.requireMayDecide(ctx, tx, actor, open); err != nil {
				return openapi.ApprovalTask{}, err
			}
			if err := s.apply(ctx, tx, scope, open, d); err != nil {
				return openapi.ApprovalTask{}, err
			}
			return loadTask(ctx, store.New(tx), scope.OrganizationID, d.taskID)
		})
		return err
	})
	return task, err
}

// lockedTask is a task whose document, workflow and own row are locked, in that order.
type lockedTask struct {
	id         uuid.UUID
	state      string
	subject    Subject
	instanceID uuid.UUID
	steps      []store.StepsOfRow
	current    int // index of this task's step
}

func (t lockedTask) step() store.StepsOfRow { return t.steps[t.current] }

func (s *Service) lock(ctx context.Context, tx pgx.Tx, organizationID, taskID uuid.UUID) (lockedTask, error) {
	queries := store.New(tx)
	parent, err := queries.SubjectOfTask(ctx, store.SubjectOfTaskParams{OrganizationID: organizationID, ID: taskID})
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedTask{}, apperr.NotFound()
	}
	if err != nil {
		return lockedTask{}, fmt.Errorf("find task: %w", err)
	}
	subjectType, subjectID := subjectOf(parent.RequisitionID, parent.PurchaseOrderID)
	subject, err := s.subjects[subjectType].LockSubject(ctx, tx, organizationID, subjectID)
	if err != nil {
		return lockedTask{}, err
	}
	locked := lockedTask{id: taskID, subject: subject}
	instance, err := queries.LockActiveInstance(ctx, store.LockActiveInstanceParams{
		OrganizationID: organizationID, RequisitionID: parent.RequisitionID, PurchaseOrderID: parent.PurchaseOrderID,
	})
	finished := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !finished {
		return lockedTask{}, fmt.Errorf("lock workflow: %w", err)
	}
	task, err := queries.LockTask(ctx, store.LockTaskParams{OrganizationID: organizationID, ID: taskID})
	if err != nil {
		return lockedTask{}, fmt.Errorf("lock task: %w", err)
	}
	locked.state = task.State
	if finished {
		return locked, nil
	}
	locked.instanceID = instance.ID
	if locked.steps, err = stepsOf(ctx, queries, organizationID, instance.WorkflowVersionID); err != nil {
		return lockedTask{}, err
	}
	locked.current = slices.IndexFunc(locked.steps, func(step store.StepsOfRow) bool { return step.ID == task.WorkflowStepID })
	if locked.current < 0 {
		return lockedTask{}, fmt.Errorf("task %s has a step outside its policy version", taskID)
	}
	return locked, nil
}

// requireMayDecide checks the actor against the document as it is now. Being a candidate
// is not enough: they must still hold the step's role and still have access to the project.
func (s *Service) requireMayDecide(ctx context.Context, tx pgx.Tx, actor authorization.Actor, task lockedTask) error {
	if slices.Contains(task.subject.Excluded, actor.UserID) {
		return &apperr.Error{
			Status: http.StatusForbidden, Code: "self_approval_forbidden",
			Detail: "Someone else must decide, because you requested or prepared this document.",
		}
	}
	err := s.projects.RequireVisible(ctx, tx, actor.OrganizationID, task.subject.ProjectID, actor.AssignedTo(authorization.ApprovalDecide))
	if err != nil {
		return err
	}
	if err := requirePending(task); err != nil {
		return err
	}
	queries := store.New(tx)
	candidates, err := queries.CandidatesOf(ctx, store.CandidatesOfParams{OrganizationID: actor.OrganizationID, TaskIds: []uuid.UUID{task.id}})
	if err != nil {
		return fmt.Errorf("load candidates: %w", err)
	}
	refusal := apperr.Forbidden("You are not an approver for this step.")
	if !slices.ContainsFunc(candidates, func(c store.CandidatesOfRow) bool { return c.MembershipID == actor.MembershipID }) {
		return refusal
	}
	approvers, err := eligible(ctx, queries, actor.OrganizationID, task.subject, task.step())
	var none *apperr.Error
	if errors.As(err, &none) {
		return refusal
	}
	if err != nil {
		return err
	}
	if !slices.Contains(approvers, actor.MembershipID) {
		return refusal
	}
	return nil
}

func requirePending(task lockedTask) error {
	switch task.state {
	case statePending:
		return nil
	case stateCancelled:
		return apperr.Conflict("invalid_state", "This approval was cancelled.")
	default:
		return apperr.Conflict("task_already_decided", "Someone has already decided this task.")
	}
}

func (s *Service) apply(ctx context.Context, tx pgx.Tx, scope database.Scope, task lockedTask, d decision) error {
	queries := store.New(tx)
	actionID, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("create action ID: %w", err)
	}
	err = queries.InsertAction(ctx, store.InsertActionParams{
		ID: actionID, OrganizationID: scope.OrganizationID, ApprovalTaskID: task.id,
		Decision: d.state, Reason: d.reason, ActorID: scope.UserID,
	})
	if err != nil {
		return fmt.Errorf("record decision: %w", err)
	}
	err = queries.SetTaskState(ctx, store.SetTaskStateParams{State: d.state, OrganizationID: scope.OrganizationID, ID: task.id})
	if err != nil {
		return fmt.Errorf("complete task: %w", err)
	}
	if err := s.advance(ctx, tx, scope, task, d); err != nil {
		return err
	}
	details := map[string]any{
		"subject_type": task.subject.Type, "subject_id": task.subject.ID, "step": task.step().Name, "decision": d.state,
	}
	err = audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "approval_task.decide",
		EntityType: "approval_task", EntityID: task.id, After: details,
	})
	if err != nil {
		return err
	}
	return outbox.Append(ctx, tx, outbox.Event{
		OrganizationID: scope.OrganizationID, Type: "approval.decided", AggregateID: task.id, Payload: details,
	})
}

// advance opens the next step or completes the document.
func (s *Service) advance(ctx context.Context, tx pgx.Tx, scope database.Scope, task lockedTask, d decision) error {
	queries := store.New(tx)
	if d.state == stateRejected {
		if err := finish(ctx, queries, scope.OrganizationID, task.instanceID, stateRejected); err != nil {
			return err
		}
		return s.subjects[task.subject.Type].OnRejected(ctx, tx, scope, task.subject.ID, *d.reason)
	}
	if next := task.current + 1; next < len(task.steps) {
		// If staff changes left nobody for the next step, this decision fails with a clear
		// error instead of leaving the document stuck without an approver.
		approvers, err := eligible(ctx, queries, scope.OrganizationID, task.subject, task.steps[next])
		if err != nil {
			return err
		}
		return openTask(ctx, queries, scope.OrganizationID, task.instanceID, task.steps[next].ID, approvers)
	}
	if err := finish(ctx, queries, scope.OrganizationID, task.instanceID, stateApproved); err != nil {
		return err
	}
	return s.subjects[task.subject.Type].OnApproved(ctx, tx, scope, task.subject.ID)
}

// RefreshCandidates rebuilds who may decide a pending task after staff changes. It never
// decides anything.
func (s *Service) RefreshCandidates(ctx context.Context, scope database.Scope, taskID uuid.UUID) (task openapi.ApprovalTask, err error) {
	err = s.guard.Do(ctx, scope, authorization.WorkflowManage, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		open, err := s.lock(ctx, tx, scope.OrganizationID, taskID)
		if err != nil {
			return err
		}
		if err := requirePending(open); err != nil {
			return err
		}
		queries := store.New(tx)
		approvers, err := eligible(ctx, queries, scope.OrganizationID, open.subject, open.step())
		if err != nil {
			return err
		}
		before, err := loadTask(ctx, queries, scope.OrganizationID, taskID)
		if err != nil {
			return err
		}
		err = queries.DeleteCandidates(ctx, store.DeleteCandidatesParams{OrganizationID: scope.OrganizationID, ApprovalTaskID: taskID})
		if err != nil {
			return fmt.Errorf("remove candidates: %w", err)
		}
		if err := insertCandidates(ctx, queries, scope.OrganizationID, taskID, approvers); err != nil {
			return err
		}
		if task, err = loadTask(ctx, queries, scope.OrganizationID, taskID); err != nil {
			return err
		}
		if !actor.Can(authorization.RequisitionRead) {
			task.GrossMinor = nil // an admin may repair the task without seeing amounts
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "approval_task.refresh_candidates",
			EntityType: "approval_task", EntityID: taskID,
			Before: map[string]any{"candidates": userIDs(before)}, After: map[string]any{"candidates": userIDs(task)},
		})
	})
	return task, err
}

func loadTask(ctx context.Context, queries *store.Queries, organizationID, taskID uuid.UUID) (openapi.ApprovalTask, error) {
	tasks, err := loadTasks(ctx, queries, store.ListTasksParams{OrganizationID: organizationID, ID: &taskID, RowLimit: 1})
	if err != nil {
		return openapi.ApprovalTask{}, err
	}
	if len(tasks) == 0 {
		return openapi.ApprovalTask{}, apperr.NotFound()
	}
	return tasks[0], nil
}

func userIDs(task openapi.ApprovalTask) []uuid.UUID {
	ids := make([]uuid.UUID, len(*task.Candidates))
	for i, candidate := range *task.Candidates {
		ids[i] = candidate.Id
	}
	return ids
}
