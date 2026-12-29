package organization

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
	"bureauflow/internal/organization/store"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/patch"
)

// Details returns what issued orders print about the organization. Every member may read it.
func (s *Service) Details(ctx context.Context, scope database.Scope) (details store.GetDetailsRow, err error) {
	err = s.guard.DoAsMember(ctx, scope, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		details, err = loadDetails(ctx, tx, scope.OrganizationID)
		return err
	})
	return details, err
}

// UpdateDetails changes what future orders print. Issued orders keep their own copy.
func (s *Service) UpdateDetails(ctx context.Context, scope database.Scope, change openapi.OrganizationPatch) (details store.GetDetailsRow, err error) {
	err = s.doLocked(ctx, scope, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		before, err := loadDetails(ctx, tx, scope.OrganizationID)
		if err != nil {
			return err
		}
		if int(before.Version) != change.Version {
			return apperr.Conflict("stale_version", "The organization has changed since you loaded it. Reload it and try again.")
		}
		err = store.New(tx).UpdateDetails(ctx, store.UpdateDetailsParams{
			LegalName: patch.Text(change.LegalName, before.LegalName), Address: patch.Text(change.Address, before.Address),
			TaxNumber: patch.Text(change.TaxNumber, before.TaxNumber), ID: scope.OrganizationID,
		})
		if err != nil {
			return fmt.Errorf("update organization: %w", err)
		}
		if details, err = loadDetails(ctx, tx, scope.OrganizationID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "organization.update",
			EntityType: "organization", EntityID: scope.OrganizationID, Before: auditedDetails(before), After: auditedDetails(details),
		})
	})
	return details, err
}

func loadDetails(ctx context.Context, tx pgx.Tx, id uuid.UUID) (store.GetDetailsRow, error) {
	details, err := store.New(tx).GetDetails(ctx, id)
	if err != nil {
		return details, fmt.Errorf("load organization: %w", err)
	}
	return details, nil
}

func auditedDetails(d store.GetDetailsRow) map[string]any {
	return map[string]any{"legal_name": d.LegalName, "address": d.Address, "tax_number": d.TaxNumber}
}

// GetOrganization implements openapi.StrictServerInterface.
func (h *Handler) GetOrganization(ctx context.Context, r openapi.GetOrganizationRequestObject) (openapi.GetOrganizationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	details, err := h.service.Details(ctx, principal.Scope(r.Params.XOrganizationId))
	if err != nil {
		return nil, err
	}
	return openapi.GetOrganization200JSONResponse{Data: toDetails(details)}, nil
}

// UpdateOrganization implements openapi.StrictServerInterface.
func (h *Handler) UpdateOrganization(ctx context.Context, r openapi.UpdateOrganizationRequestObject) (openapi.UpdateOrganizationResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	details, err := h.service.UpdateDetails(ctx, principal.Scope(r.Params.XOrganizationId), *r.Body)
	if err != nil {
		return nil, err
	}
	return openapi.UpdateOrganization200JSONResponse{Data: toDetails(details)}, nil
}

func toDetails(d store.GetDetailsRow) openapi.OrganizationDetails {
	return openapi.OrganizationDetails{
		Id: d.ID, Name: d.Name, Slug: d.Slug, LegalName: d.LegalName, Address: d.Address,
		TaxNumber: d.TaxNumber, Version: int(d.Version),
	}
}
