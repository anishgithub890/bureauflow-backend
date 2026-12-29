// Package app wires the modules into one HTTP API.
package app

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"bureauflow/internal/activity"
	"bureauflow/internal/attachment"
	"bureauflow/internal/auditlog"
	"bureauflow/internal/authorization"
	"bureauflow/internal/budget"
	"bureauflow/internal/identity"
	"bureauflow/internal/invoice"
	"bureauflow/internal/notification"
	"bureauflow/internal/openapi"
	"bureauflow/internal/organization"
	"bureauflow/internal/payment"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/contract"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/platform/httpserver"
	"bureauflow/internal/platform/ratelimit"
	"bureauflow/internal/project"
	"bureauflow/internal/purchaseorder"
	"bureauflow/internal/quotation"
	"bureauflow/internal/receiving"
	"bureauflow/internal/reporting"
	"bureauflow/internal/requisition"
	"bureauflow/internal/supplier"
	"bureauflow/internal/workflow"
)

// BasePath prefixes every API route.
const BasePath = "/api/v1"

// Dependencies are the outside services the API needs.
type Dependencies struct {
	DB            *database.DB
	Logger        *slog.Logger
	Authenticator *identity.Authenticator
	Limiter       *ratelimit.Limiter
	Mailer        organization.Mailer
	Files         attachment.Signer
	WebBaseURL    string
}

// Embedded types need distinct names to be combined in one struct.
type (
	organizationHandler = organization.Handler
	projectHandler      struct{ *project.Handler }
	auditHandler        struct{ *auditlog.Handler }
	budgetHandler       struct{ *budget.Handler }
	workflowHandler     struct{ *workflow.Handler }
	requisitionHandler  struct{ *requisition.Handler }
	supplierHandler     struct{ *supplier.Handler }
	quotationHandler    struct{ *quotation.Handler }
	orderHandler        struct{ *purchaseorder.Handler }
	receiptHandler      struct{ *receiving.Handler }
	invoiceHandler      struct{ *invoice.Handler }
	paymentHandler      struct{ *payment.Handler }
	notificationHandler struct{ *notification.Handler }
	activityHandler     struct{ *activity.Handler }
	reportHandler       struct{ *reporting.Handler }
	attachmentHandler   struct{ *attachment.Handler }
)

// server implements openapi.StrictServerInterface with the handlers of each module.
type server struct {
	*organizationHandler
	projectHandler
	auditHandler
	budgetHandler
	workflowHandler
	requisitionHandler
	supplierHandler
	quotationHandler
	orderHandler
	receiptHandler
	invoiceHandler
	paymentHandler
	notificationHandler
	activityHandler
	reportHandler
	attachmentHandler
}

// Mount adds the API routes to router.
func Mount(router chi.Router, deps Dependencies) error {
	spec, err := openapi.GetSpec()
	if err != nil {
		return fmt.Errorf("read API contract: %w", err)
	}
	writeError := httpserver.WriteError(deps.Logger)
	validate, err := contract.Validate(spec, BasePath, writeError)
	if err != nil {
		return err
	}

	guard := authorization.NewGuard(deps.DB, organization.Memberships{})
	subjects := map[openapi.SubjectType]workflow.SubjectHandler{
		openapi.SubjectTypeREQUISITION:   requisition.Approvals{},
		openapi.SubjectTypePURCHASEORDER: purchaseorder.Approvals{},
	}
	handlers := server{
		organizationHandler: organization.NewHandler(organization.NewService(
			deps.DB, guard, deps.Mailer, project.Assignments{}, workflow.Defaults{}, deps.WebBaseURL)),
		projectHandler:      projectHandler{project.NewHandler(project.NewService(guard, organization.Memberships{}))},
		auditHandler:        auditHandler{auditlog.NewHandler(guard)},
		budgetHandler:       budgetHandler{budget.NewHandler(budget.NewService(guard))},
		workflowHandler:     workflowHandler{workflow.NewHandler(workflow.NewService(guard, subjects))},
		requisitionHandler:  requisitionHandler{requisition.NewHandler(requisition.NewService(guard, purchaseorder.LiveOrders{}))},
		supplierHandler:     supplierHandler{supplier.NewHandler(supplier.NewService(guard))},
		quotationHandler:    quotationHandler{quotation.NewHandler(quotation.NewService(guard, purchaseorder.LiveOrders{}))},
		orderHandler:        orderHandler{purchaseorder.NewHandler(purchaseorder.NewService(guard, invoice.Directory{}))},
		receiptHandler:      receiptHandler{receiving.NewHandler(receiving.NewService(guard, invoice.Directory{}))},
		invoiceHandler:      invoiceHandler{invoice.NewHandler(invoice.NewService(guard))},
		paymentHandler:      paymentHandler{payment.NewHandler(payment.NewService(guard))},
		notificationHandler: notificationHandler{notification.NewHandler(guard)},
		activityHandler:     activityHandler{activity.NewHandler(activity.NewService(guard))},
		reportHandler:       reportHandler{reporting.NewHandler(reporting.NewService(guard))},
		attachmentHandler:   attachmentHandler{attachment.NewHandler(attachment.NewService(guard, deps.Files))},
	}
	malformed := func(w http.ResponseWriter, r *http.Request, _ error) {
		writeError(w, r, apperr.Malformed("The request could not be read."))
	}
	strict := openapi.NewStrictHandlerWithOptions(handlers, nil, openapi.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: malformed, ResponseErrorHandlerFunc: writeError,
	})

	router.Route(BasePath, func(api chi.Router) {
		api.Use(deps.Authenticator.Middleware, limitRate(deps.Limiter, writeError), validate)
		openapi.HandlerWithOptions(strict, openapi.ChiServerOptions{BaseRouter: api, ErrorHandlerFunc: malformed})
	})
	return nil
}
