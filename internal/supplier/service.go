// Package supplier manages the companies an organization buys from.
package supplier

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/platform/patch"
	"bureauflow/internal/supplier/store"
)

const (
	codeConstraint = "suppliers_code_key"
	nameConstraint = "suppliers_name_key"
)

// Service implements the use cases of this module.
type Service struct{ guard *authorization.Guard }

// NewService returns a Service.
func NewService(guard *authorization.Guard) *Service { return &Service{guard: guard} }

// Filter narrows a list. Nil fields match everything.
type Filter struct {
	IsActive *bool
	Search   *string // part of the name or code
}

// List returns one page of suppliers.
func (s *Service) List(ctx context.Context, scope database.Scope, filter Filter, page pagination.Page) (suppliers []store.ListSuppliersRow, next *string, err error) {
	err = s.guard.Do(ctx, scope, authorization.SupplierRead, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		rows, err := store.New(tx).ListSuppliers(ctx, store.ListSuppliersParams{
			OrganizationID: scope.OrganizationID, IsActive: filter.IsActive, Search: filter.Search,
			BeforeTime: page.BeforeTime, BeforeID: page.BeforeID, RowLimit: page.RowLimit(),
		})
		if err != nil {
			return fmt.Errorf("list suppliers: %w", err)
		}
		suppliers, next, err = pagination.Cut(page, rows, func(r store.ListSuppliersRow) (time.Time, uuid.UUID) { return r.CreatedAt, r.ID })
		return err
	})
	return suppliers, next, err
}

// Get returns one supplier.
func (s *Service) Get(ctx context.Context, scope database.Scope, id uuid.UUID) (supplier store.ListSuppliersRow, err error) {
	err = s.guard.Do(ctx, scope, authorization.SupplierRead, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		supplier, err = load(ctx, tx, scope.OrganizationID, id)
		return err
	})
	return supplier, err
}

// Create adds a supplier.
func (s *Service) Create(ctx context.Context, scope database.Scope, input openapi.SupplierCreate) (supplier store.ListSuppliersRow, err error) {
	name, err := apperr.RequiredText("name", input.Name)
	if err != nil {
		return supplier, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return supplier, fmt.Errorf("create supplier ID: %w", err)
	}
	err = s.guard.Do(ctx, scope, authorization.SupplierManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		err := store.New(tx).InsertSupplier(ctx, store.InsertSupplierParams{
			ID: id, OrganizationID: scope.OrganizationID, Code: input.Code, Name: name,
			ContactName: patch.Text(input.ContactName, ""), Email: patch.Text(input.Email, ""),
			Phone: patch.Text(input.Phone, ""), Address: patch.Text(input.Address, ""),
			TaxNumber: patch.Text(input.TaxNumber, ""), PaymentTerms: patch.Text(input.PaymentTerms, ""),
		})
		if err != nil {
			return translate(err)
		}
		if supplier, err = load(ctx, tx, scope.OrganizationID, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "supplier.create",
			EntityType: "supplier", EntityID: id, After: audited(supplier),
		})
	})
	return supplier, err
}

// Update edits a supplier or switches it on or off. Issued orders keep their own copy.
func (s *Service) Update(ctx context.Context, scope database.Scope, id uuid.UUID, change openapi.SupplierPatch) (supplier store.ListSuppliersRow, err error) {
	err = s.guard.Do(ctx, scope, authorization.SupplierManage, func(ctx context.Context, tx pgx.Tx, _ authorization.Actor) error {
		before, err := lock(ctx, tx, scope.OrganizationID, id)
		if err != nil {
			return err
		}
		if int(before.Version) != change.Version {
			return apperr.Conflict("stale_version", "This supplier has changed since you loaded it. Reload it and try again.")
		}
		name, err := patch.Required("name", change.Name, before.Name)
		if err != nil {
			return err
		}
		err = store.New(tx).UpdateSupplier(ctx, store.UpdateSupplierParams{
			Name: name, ContactName: patch.Text(change.ContactName, before.ContactName),
			Email: patch.Text(change.Email, before.Email), Phone: patch.Text(change.Phone, before.Phone),
			Address: patch.Text(change.Address, before.Address), TaxNumber: patch.Text(change.TaxNumber, before.TaxNumber),
			PaymentTerms: patch.Text(change.PaymentTerms, before.PaymentTerms), IsActive: patch.Or(change.IsActive, before.IsActive),
			OrganizationID: scope.OrganizationID, ID: id,
		})
		if err != nil {
			return translate(err)
		}
		if supplier, err = load(ctx, tx, scope.OrganizationID, id); err != nil {
			return err
		}
		after := audited(supplier)
		after["contact_changed"] = before.ContactName != supplier.ContactName || before.Email != supplier.Email || before.Phone != supplier.Phone
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "supplier.update",
			EntityType: "supplier", EntityID: id, Before: audited(before), After: after,
		})
	})
	return supplier, err
}

// audited leaves out the contact person's details: the audit log is kept forever.
func audited(s store.ListSuppliersRow) map[string]any {
	return map[string]any{
		"code": s.Code, "name": s.Name, "address": s.Address, "tax_number": s.TaxNumber,
		"payment_terms": s.PaymentTerms, "is_active": s.IsActive,
	}
}

func load(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (store.ListSuppliersRow, error) {
	rows, err := store.New(tx).ListSuppliers(ctx, store.ListSuppliersParams{OrganizationID: organizationID, ID: &id, RowLimit: 1})
	if err != nil {
		return store.ListSuppliersRow{}, fmt.Errorf("load supplier: %w", err)
	}
	if len(rows) == 0 {
		return store.ListSuppliersRow{}, apperr.NotFound()
	}
	return rows[0], nil
}

func lock(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) (store.ListSuppliersRow, error) {
	row, err := store.New(tx).LockSupplier(ctx, store.LockSupplierParams{OrganizationID: organizationID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ListSuppliersRow{}, apperr.NotFound()
	}
	if err != nil {
		return store.ListSuppliersRow{}, fmt.Errorf("lock supplier: %w", err)
	}
	return store.ListSuppliersRow(row), nil
}

func translate(err error) error {
	switch {
	case database.IsUniqueViolation(err, codeConstraint):
		return apperr.Conflict("duplicate", "A supplier with this code already exists.")
	case database.IsUniqueViolation(err, nameConstraint):
		return apperr.Conflict("duplicate", "A supplier with this name already exists.")
	default:
		return fmt.Errorf("save supplier: %w", err)
	}
}

// Directory answers questions other modules have about suppliers.
type Directory struct{}

// RequireActive refuses unknown and inactive suppliers.
func (Directory) RequireActive(ctx context.Context, tx pgx.Tx, organizationID, id uuid.UUID) error {
	active, err := store.New(tx).SupplierIsActive(ctx, store.SupplierIsActiveParams{OrganizationID: organizationID, ID: id})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("check supplier: %w", err)
	}
	if !active {
		return apperr.Invalid(apperr.Field{Field: "supplier_id", Message: "is not an active supplier"})
	}
	return nil
}
