// Package project manages projects, their sites and members, and cost categories.
package project

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/project/store"
)

const (
	codeConstraint     = "projects_organization_id_code_key"
	siteConstraint     = "sites_organization_id_project_id_name_key"
	categoryConstraint = "cost_categories_organization_id_name_key"
)

// MemberChecker confirms that IDs belong to active members. The organization module
// implements it.
type MemberChecker interface {
	AllActive(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, ids []uuid.UUID) (bool, error)
}

// Service implements the use cases of this module.
type Service struct {
	guard   *authorization.Guard
	members MemberChecker
}

// NewService returns a Service.
func NewService(guard *authorization.Guard, members MemberChecker) *Service {
	return &Service{guard: guard, members: members}
}

// Assignments removes project assignments when a member leaves.
type Assignments struct{}

// OnMemberRevoked implements organization.RevocationHook.
func (Assignments) OnMemberRevoked(ctx context.Context, tx pgx.Tx, organizationID, membershipID uuid.UUID) error {
	err := store.New(tx).DeleteMemberAssignments(ctx, store.DeleteMemberAssignmentsParams{
		OrganizationID: organizationID, MembershipID: membershipID,
	})
	if err != nil {
		return fmt.Errorf("remove project assignments: %w", err)
	}
	return nil
}

// List returns one page of the projects the caller may see.
func (s *Service) List(ctx context.Context, scope database.Scope, page pagination.Page) (projects []store.ListProjectsRow, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		rows, err := store.New(tx).ListProjects(ctx, store.ListProjectsParams{
			OrganizationID: scope.OrganizationID, AssignedTo: actor.AssignedTo(authorization.ProjectRead),
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list projects: %w", err)
		}
		projects, next, err = pagination.Cut(page, rows, func(p store.ListProjectsRow) (time.Time, uuid.UUID) { return p.CreatedAt, p.ID })
		return err
	})
	return projects, next, err
}

// Create adds a project.
func (s *Service) Create(ctx context.Context, scope database.Scope, code, name string) (created store.LockProjectRow, err error) {
	name, err = apperr.RequiredText("name", name)
	if err != nil {
		return created, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return created, fmt.Errorf("create project ID: %w", err)
	}
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		err := store.New(tx).InsertProject(ctx, store.InsertProjectParams{
			ID: id, OrganizationID: scope.OrganizationID, Code: code, Name: name,
		})
		if database.IsUniqueViolation(err, codeConstraint) {
			return apperr.Conflict("duplicate", "A project with this code already exists.")
		}
		if err != nil {
			return fmt.Errorf("create project: %w", err)
		}
		if created, err = lockProject(ctx, tx, scope.OrganizationID, id); err != nil {
			return err
		}
		return record(ctx, tx, scope, "project.create", "project", id, map[string]any{"code": code, "name": name})
	})
	return created, err
}

// SetMembers replaces the members assigned to a project.
func (s *Service) SetMembers(ctx context.Context, scope database.Scope, projectID uuid.UUID, memberIDs []uuid.UUID) (project store.LockProjectRow, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		if project, err = lockProject(ctx, tx, scope.OrganizationID, projectID); err != nil {
			return err
		}
		allActive, err := s.members.AllActive(ctx, tx, scope.OrganizationID, memberIDs)
		if err != nil {
			return err
		}
		if !allActive {
			return apperr.Invalid(apperr.Field{Field: "member_ids", Message: "must contain only active members of this organization"})
		}
		queries := store.New(tx)
		before, err := queries.ProjectMemberIDs(ctx, store.ProjectMemberIDsParams{OrganizationID: scope.OrganizationID, ProjectID: projectID})
		if err != nil {
			return fmt.Errorf("load project members: %w", err)
		}
		err = queries.DeleteProjectMembers(ctx, store.DeleteProjectMembersParams{OrganizationID: scope.OrganizationID, ProjectID: projectID})
		if err != nil {
			return fmt.Errorf("remove project members: %w", err)
		}
		err = queries.InsertProjectMembers(ctx, store.InsertProjectMembersParams{
			OrganizationID: scope.OrganizationID, ProjectID: projectID, MembershipIds: memberIDs,
		})
		if err != nil {
			return fmt.Errorf("add project members: %w", err)
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "project.set_members",
			EntityType: "project", EntityID: projectID,
			Before: map[string]any{"member_ids": before}, After: map[string]any{"member_ids": memberIDs},
		})
	})
	return project, err
}

// ListSites returns the sites of a project the caller may see.
func (s *Service) ListSites(ctx context.Context, scope database.Scope, projectID uuid.UUID) (sites []store.ListSitesRow, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectRead, func(ctx context.Context, tx pgx.Tx, actor authorization.Actor) error {
		queries := store.New(tx)
		visible, err := queries.ProjectVisible(ctx, store.ProjectVisibleParams{
			OrganizationID: scope.OrganizationID, ID: projectID, AssignedTo: actor.AssignedTo(authorization.ProjectRead),
		})
		if err != nil {
			return fmt.Errorf("check project: %w", err)
		}
		if !visible {
			return apperr.NotFound()
		}
		sites, err = queries.ListSites(ctx, store.ListSitesParams{OrganizationID: scope.OrganizationID, ProjectID: projectID})
		if err != nil {
			return fmt.Errorf("list sites: %w", err)
		}
		return nil
	})
	return sites, err
}

// CreateSite adds a site to a project.
func (s *Service) CreateSite(ctx context.Context, scope database.Scope, projectID uuid.UUID, name, address string) (site store.ListSitesRow, err error) {
	name, err = apperr.RequiredText("name", name)
	if err != nil {
		return site, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return site, fmt.Errorf("create site ID: %w", err)
	}
	site = store.ListSitesRow{ID: id, ProjectID: projectID, Name: name, Address: strings.TrimSpace(address)}
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		if _, err := lockProject(ctx, tx, scope.OrganizationID, projectID); err != nil {
			return err
		}
		err := store.New(tx).InsertSite(ctx, store.InsertSiteParams{
			ID: id, OrganizationID: scope.OrganizationID, ProjectID: projectID, Name: site.Name, Address: site.Address,
		})
		if database.IsUniqueViolation(err, siteConstraint) {
			return apperr.Conflict("duplicate", "This project already has a site with that name.")
		}
		if err != nil {
			return fmt.Errorf("create site: %w", err)
		}
		return record(ctx, tx, scope, "site.create", "site", id, map[string]any{"project_id": projectID, "name": name})
	})
	return site, err
}

// ListCategories returns all cost categories.
func (s *Service) ListCategories(ctx context.Context, scope database.Scope) (categories []store.ListCostCategoriesRow, err error) {
	err = s.guard.Do(ctx, scope, authorization.ProjectRead, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		categories, err = store.New(tx).ListCostCategories(ctx, scope.OrganizationID)
		if err != nil {
			return fmt.Errorf("list cost categories: %w", err)
		}
		return nil
	})
	return categories, err
}

// CreateCategory adds a cost category.
func (s *Service) CreateCategory(ctx context.Context, scope database.Scope, name string) (category store.ListCostCategoriesRow, err error) {
	name, err = apperr.RequiredText("name", name)
	if err != nil {
		return category, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return category, fmt.Errorf("create cost category ID: %w", err)
	}
	err = s.guard.Do(ctx, scope, authorization.ProjectManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		err := store.New(tx).InsertCostCategory(ctx, store.InsertCostCategoryParams{ID: id, OrganizationID: scope.OrganizationID, Name: name})
		if database.IsUniqueViolation(err, categoryConstraint) {
			return apperr.Conflict("duplicate", "A cost category with this name already exists.")
		}
		if err != nil {
			return fmt.Errorf("create cost category: %w", err)
		}
		return record(ctx, tx, scope, "cost_category.create", "cost_category", id, map[string]any{"name": name})
	})
	return store.ListCostCategoriesRow{ID: id, Name: name, IsActive: true}, err
}

func lockProject(ctx context.Context, tx pgx.Tx, organizationID, projectID uuid.UUID) (store.LockProjectRow, error) {
	row, err := store.New(tx).LockProject(ctx, store.LockProjectParams{OrganizationID: organizationID, ID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, apperr.NotFound()
	}
	if err != nil {
		return row, fmt.Errorf("lock project: %w", err)
	}
	return row, nil
}

func record(ctx context.Context, tx pgx.Tx, scope database.Scope, action, entityType string, id uuid.UUID, after map[string]any) error {
	return audit.Record(ctx, tx, audit.Entry{
		OrganizationID: scope.OrganizationID, ActorID: scope.UserID,
		Action: action, EntityType: entityType, EntityID: id, After: after,
	})
}
