package project

import (
	"context"

	"bureauflow/internal/identity"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/pagination"
	"bureauflow/internal/project/store"
)

// Handler maps HTTP requests to the Service.
type Handler struct{ service *Service }

// NewHandler returns a Handler.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// ListProjects implements openapi.StrictServerInterface.
func (h *Handler) ListProjects(ctx context.Context, r openapi.ListProjectsRequestObject) (openapi.ListProjectsResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	page, err := pagination.Parse(r.Params.Cursor, r.Params.Limit)
	if err != nil {
		return nil, err
	}
	projects, next, err := h.service.List(ctx, principal.Scope(r.Params.XOrganizationId), page)
	if err != nil {
		return nil, err
	}
	data := make([]openapi.Project, len(projects))
	for i, project := range projects {
		data[i] = toProject(store.LockProjectRow(project))
	}
	return openapi.ListProjects200JSONResponse{Data: data, Meta: openapi.PageMeta{NextCursor: next}}, nil
}

// CreateProject implements openapi.StrictServerInterface.
func (h *Handler) CreateProject(ctx context.Context, r openapi.CreateProjectRequestObject) (openapi.CreateProjectResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	created, err := h.service.Create(ctx, principal.Scope(r.Params.XOrganizationId), r.Body.Code, r.Body.Name)
	if err != nil {
		return nil, err
	}
	return openapi.CreateProject201JSONResponse{Data: toProject(created)}, nil
}

// SetProjectMembers implements openapi.StrictServerInterface.
func (h *Handler) SetProjectMembers(ctx context.Context, r openapi.SetProjectMembersRequestObject) (openapi.SetProjectMembersResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	updated, err := h.service.SetMembers(ctx, principal.Scope(r.Params.XOrganizationId), r.Id, r.Body.MemberIds)
	if err != nil {
		return nil, err
	}
	project := toProject(updated)
	project.MemberIds = &r.Body.MemberIds
	return openapi.SetProjectMembers200JSONResponse{Data: project}, nil
}

// ListSites implements openapi.StrictServerInterface.
func (h *Handler) ListSites(ctx context.Context, r openapi.ListSitesRequestObject) (openapi.ListSitesResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	sites, err := h.service.ListSites(ctx, principal.Scope(r.Params.XOrganizationId), r.Params.ProjectId)
	if err != nil {
		return nil, err
	}
	data := make([]openapi.Site, len(sites))
	for i, site := range sites {
		data[i] = toSite(site)
	}
	return openapi.ListSites200JSONResponse{Data: data}, nil
}

// CreateSite implements openapi.StrictServerInterface.
func (h *Handler) CreateSite(ctx context.Context, r openapi.CreateSiteRequestObject) (openapi.CreateSiteResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	address := ""
	if r.Body.Address != nil {
		address = *r.Body.Address
	}
	site, err := h.service.CreateSite(ctx, principal.Scope(r.Params.XOrganizationId), r.Body.ProjectId, r.Body.Name, address)
	if err != nil {
		return nil, err
	}
	return openapi.CreateSite201JSONResponse{Data: toSite(site)}, nil
}

// ListCostCategories implements openapi.StrictServerInterface.
func (h *Handler) ListCostCategories(ctx context.Context, r openapi.ListCostCategoriesRequestObject) (openapi.ListCostCategoriesResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	categories, err := h.service.ListCategories(ctx, principal.Scope(r.Params.XOrganizationId))
	if err != nil {
		return nil, err
	}
	data := make([]openapi.CostCategory, len(categories))
	for i, category := range categories {
		data[i] = openapi.CostCategory{Id: category.ID, Name: category.Name, IsActive: category.IsActive}
	}
	return openapi.ListCostCategories200JSONResponse{Data: data}, nil
}

// CreateCostCategory implements openapi.StrictServerInterface.
func (h *Handler) CreateCostCategory(ctx context.Context, r openapi.CreateCostCategoryRequestObject) (openapi.CreateCostCategoryResponseObject, error) {
	principal, err := identity.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	created, err := h.service.CreateCategory(ctx, principal.Scope(r.Params.XOrganizationId), r.Body.Name)
	if err != nil {
		return nil, err
	}
	return openapi.CreateCostCategory201JSONResponse{Data: openapi.CostCategory{
		Id: created.ID, Name: created.Name, IsActive: created.IsActive,
	}}, nil
}

func toProject(p store.LockProjectRow) openapi.Project {
	return openapi.Project{Id: p.ID, Code: p.Code, Name: p.Name, Status: openapi.ProjectStatus(p.Status)}
}

func toSite(s store.ListSitesRow) openapi.Site {
	return openapi.Site{Id: s.ID, ProjectId: s.ProjectID, Name: s.Name, Address: &s.Address}
}
