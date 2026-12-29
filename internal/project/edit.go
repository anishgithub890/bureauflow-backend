package project

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/project/store"
)

// Detail is a project. Members is nil if the caller may not see them.
type Detail struct {
	store.LockProjectRow
	Members *[]store.ProjectMembersRow
}

// Get returns one project, with its members for those who manage projects.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (detail Detail, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		rows, err := store.New(tx).ListProjects(ctx, store.ListProjectsParams{
			OrganizationID: scope.OrganizationID, ID: &id, AssignedTo: actor.AssignedTo(authorization.ProjectRead), RowLimit: 1,
		})
		if err != nil {
			return fmt.Errorf("load project: %w", err)
		}
		if len(rows) == 0 {
			return apperr.NotFound()
		}
		detail = Detail{LockProjectRow: store.LockProjectRow(rows[0])}
		if !actor.Can(authorization.ProjectManage) {
			return nil
		}
		detail, err = withMembers(ctx, tx, scope.OrganizationID, detail.LockProjectRow)
		return err
	})
	return detail, err
}

// Changes lists new values. Nil fields stay as they are.
type Changes struct {
	Name     *string
	Status   *string // projects only
	Address  *string // sites only
	IsActive *bool   // sites and cost categories only
}

// Update renames, archives or reactivates a project.
func (s *Service) Update(ctx context.Context, scope database.Scope, id uuid.UUID, version int, changes Changes) (detail Detail, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		before, err := lockVersion(ctx, tx, scope.OrganizationID, id, version)
		if err != nil {
			return err
		}
		name, err := newName(changes.Name, before.Name)
		if err != nil {
			return err
		}
		detail, err = save(ctx, tx, scope.OrganizationID, before, name, valueOr(changes.Status, before.Status))
		if err != nil {
			return err
		}
		return recordChange(ctx, tx, scope, "project.update", "project", id,
			map[string]any{"name": before.Name, "status": before.Status},
			map[string]any{"name": detail.Name, "status": detail.Status})
	})
	return detail, err
}

// SetMembers replaces the members assigned to a project.
func (s *Service) SetMembers(ctx context.Context, scope database.Scope, id uuid.UUID, version int, memberIDs []uuid.UUID) (detail Detail, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		project, err := lockVersion(ctx, tx, scope.OrganizationID, id, version)
		if err != nil {
			return err
		}
		allActive, err := s.members.AllActive(ctx, tx, scope.OrganizationID, memberIDs)
		if err != nil {
			return err
		}
		if !allActive {
			return apperr.Invalid(apperr.Field{Field: "member_ids", Message: "must contain only active members of this organization"})
		}
		before, err := withMembers(ctx, tx, scope.OrganizationID, project)
		if err != nil {
			return err
		}
		if err := replaceMembers(ctx, tx, scope.OrganizationID, id, memberIDs); err != nil {
			return err
		}
		if detail, err = save(ctx, tx, scope.OrganizationID, project, project.Name, project.Status); err != nil {
			return err
		}
		return recordChange(ctx, tx, scope, "project.set_members", "project", id,
			map[string]any{"member_ids": before.memberIDs()}, map[string]any{"member_ids": detail.memberIDs()})
	})
	return detail, err
}

// UpdateSite edits a site or switches it on or off.
func (s *Service) UpdateSite(ctx context.Context, scope database.Scope, id uuid.UUID, changes Changes) (site store.ListSitesRow, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		queries := store.New(tx)
		row, err := queries.LockSite(ctx, store.LockSiteParams{OrganizationID: scope.OrganizationID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound()
		}
		if err != nil {
			return fmt.Errorf("lock site: %w", err)
		}
		name, err := newName(changes.Name, row.Name)
		if err != nil {
			return err
		}
		site = store.ListSitesRow{
			ID: id, ProjectID: row.ProjectID, Name: name, IsActive: valueOr(changes.IsActive, row.IsActive),
			Address: strings.TrimSpace(valueOr(changes.Address, row.Address)),
		}
		err = queries.UpdateSite(ctx, store.UpdateSiteParams{
			Name: site.Name, Address: site.Address, IsActive: site.IsActive, OrganizationID: scope.OrganizationID, ID: id,
		})
		if database.IsUniqueViolation(err, siteConstraint) {
			return apperr.Conflict("duplicate", "This project already has a site with that name.")
		}
		if err != nil {
			return fmt.Errorf("update site: %w", err)
		}
		return recordChange(ctx, tx, scope, "site.update", "site", id,
			map[string]any{"name": row.Name, "address": row.Address, "is_active": row.IsActive},
			map[string]any{"name": site.Name, "address": site.Address, "is_active": site.IsActive})
	})
	return site, err
}

// UpdateCategory renames a cost category or switches it on or off.
func (s *Service) UpdateCategory(ctx context.Context, scope database.Scope, id uuid.UUID, changes Changes) (category store.ListCostCategoriesRow, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		queries := store.New(tx)
		row, err := queries.LockCostCategory(ctx, store.LockCostCategoryParams{OrganizationID: scope.OrganizationID, ID: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound()
		}
		if err != nil {
			return fmt.Errorf("lock cost category: %w", err)
		}
		name, err := newName(changes.Name, row.Name)
		if err != nil {
			return err
		}
		category = store.ListCostCategoriesRow{ID: id, Name: name, IsActive: valueOr(changes.IsActive, row.IsActive)}
		err = queries.UpdateCostCategory(ctx, store.UpdateCostCategoryParams{
			Name: category.Name, IsActive: category.IsActive, OrganizationID: scope.OrganizationID, ID: id,
		})
		if database.IsUniqueViolation(err, categoryConstraint) {
			return apperr.Conflict("duplicate", "A cost category with this name already exists.")
		}
		if err != nil {
			return fmt.Errorf("update cost category: %w", err)
		}
		return recordChange(ctx, tx, scope, "cost_category.update", "cost_category", id,
			map[string]any{"name": row.Name, "is_active": row.IsActive},
			map[string]any{"name": category.Name, "is_active": category.IsActive})
	})
	return category, err
}

func lockVersion(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID, version int) (store.LockProjectRow, error) {
	row, err := lockProject(ctx, tx, organizationID, id)
	if err != nil {
		return row, err
	}
	if int(row.Version) != version {
		return row, apperr.Conflict("stale_version", "This project has changed since you loaded it. Reload it and try again.")
	}
	return row, nil
}

// save stores the project under its next version and returns it as it is now.
func save(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, project store.LockProjectRow, name, status string) (Detail, error) {
	err := store.New(tx).UpdateProject(ctx, store.UpdateProjectParams{
		Name: name, Status: status, OrganizationID: organizationID, ID: project.ID,
	})
	if err != nil {
		return Detail{}, fmt.Errorf("update project: %w", err)
	}
	updated, err := lockProject(ctx, tx, organizationID, project.ID)
	if err != nil {
		return Detail{}, err
	}
	return withMembers(ctx, tx, organizationID, updated)
}

func replaceMembers(ctx context.Context, tx pgx.Tx, organizationID, projectID uuid.UUID, memberIDs []uuid.UUID) error {
	queries := store.New(tx)
	err := queries.DeleteProjectMembers(ctx, store.DeleteProjectMembersParams{OrganizationID: organizationID, ProjectID: projectID})
	if err != nil {
		return fmt.Errorf("remove project members: %w", err)
	}
	err = queries.InsertProjectMembers(ctx, store.InsertProjectMembersParams{
		OrganizationID: organizationID, ProjectID: projectID, MembershipIds: memberIDs,
	})
	if err != nil {
		return fmt.Errorf("add project members: %w", err)
	}
	return nil
}

func withMembers(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, project store.LockProjectRow) (Detail, error) {
	members, err := store.New(tx).ProjectMembers(ctx, store.ProjectMembersParams{OrganizationID: organizationID, ProjectID: project.ID})
	if err != nil {
		return Detail{}, fmt.Errorf("load project members: %w", err)
	}
	return Detail{LockProjectRow: project, Members: &members}, nil
}

func (d Detail) memberIDs() []uuid.UUID {
	ids := make([]uuid.UUID, len(*d.Members))
	for i, member := range *d.Members {
		ids[i] = member.ID
	}
	return ids
}

func newName(change *string, current string) (string, error) {
	if change == nil {
		return current, nil
	}
	return apperr.RequiredText("name", *change)
}

func valueOr[T any](change *T, current T) T {
	if change == nil {
		return current
	}
	return *change
}

func recordChange(ctx context.Context, tx pgx.Tx, scope database.Scope, action, entityType string, id uuid.UUID, before, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID,
		Action: action, EntityType: entityType, EntityID: id, Before: before, After: after,
	})
}
