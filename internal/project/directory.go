package project

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/project/store"
)

const statusActive = "ACTIVE"

// Directory answers questions other modules have about projects.
type Directory struct{}

// RequireActive refuses unknown and archived projects. With assignedTo, a project that
// member is not assigned to looks unknown.
func (Directory) RequireActive(ctx context.Context, tx pgx.Tx, organizationID, projectID uuid.UUID, assignedTo *uuid.UUID) error {
	status, err := store.New(tx).ProjectStatus(ctx, store.ProjectStatusParams{
		OrganizationID: organizationID, ID: projectID, AssignedTo: assignedTo,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.NotFound()
	}
	if err != nil {
		return fmt.Errorf("check project: %w", err)
	}
	if status != statusActive {
		return apperr.Conflict("invalid_state", "This project is archived.")
	}
	return nil
}

// RequireVisible refuses projects outside the caller's view. A nil assignedTo sees all.
func (Directory) RequireVisible(ctx context.Context, tx pgx.Tx, organizationID, projectID uuid.UUID, assignedTo *uuid.UUID) error {
	visible, err := store.New(tx).ProjectVisible(ctx, store.ProjectVisibleParams{
		OrganizationID: organizationID, ID: projectID, AssignedTo: assignedTo,
	})
	if err != nil {
		return fmt.Errorf("check project: %w", err)
	}
	if !visible {
		return apperr.NotFound()
	}
	return nil
}

// RequireCategory refuses unknown and inactive cost categories.
func (Directory) RequireCategory(ctx context.Context, tx pgx.Tx, organizationID, categoryID uuid.UUID) error {
	active, err := store.New(tx).CategoryIsActive(ctx, store.CategoryIsActiveParams{OrganizationID: organizationID, ID: categoryID})
	if err != nil {
		return fmt.Errorf("check cost category: %w", err)
	}
	if !active {
		return apperr.Invalid(apperr.Field{Field: "cost_category_id", Message: "is not an active cost category"})
	}
	return nil
}

// RequireSite refuses inactive sites and those of other projects.
func (Directory) RequireSite(ctx context.Context, tx pgx.Tx, organizationID, projectID, siteID uuid.UUID) error {
	usable, err := store.New(tx).SiteIsUsable(ctx, store.SiteIsUsableParams{
		OrganizationID: organizationID, ProjectID: projectID, ID: siteID,
	})
	if err != nil {
		return fmt.Errorf("check site: %w", err)
	}
	if !usable {
		return apperr.Invalid(apperr.Field{Field: "site_id", Message: "is not an active site of this project"})
	}
	return nil
}
