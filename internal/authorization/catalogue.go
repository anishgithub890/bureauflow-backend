package authorization

import (
	"slices"

	"bureauflow/internal/platform/apperr"
)

// Permission names one action.
type Permission string

// Permissions used so far. The catalogue below already grants those of later slices, so
// existing tenants will not need a data migration.
const (
	MemberManage      Permission = "member.manage"
	ProjectManage     Permission = "project.manage"
	ProjectRead       Permission = "project.read"
	AuditRead         Permission = "audit.read"
	WorkflowManage    Permission = "workflow.manage"
	BudgetRead        Permission = "budget.read"
	BudgetAdjust      Permission = "budget.adjust"
	BudgetCreate      Permission = "budget.create"
	BudgetApprove     Permission = "budget.approve"
	RequisitionCreate Permission = "requisition.create"
	RequisitionSubmit Permission = "requisition.submit"
	RequisitionCancel Permission = "requisition.cancel"
	RequisitionRead   Permission = "requisition.read"
	ApprovalDecide    Permission = "approval.decide"
	SupplierManage    Permission = "supplier.manage"
	SupplierRead      Permission = "supplier.read"
	QuotationManage   Permission = "quotation.manage"
	QuotationRead     Permission = "quotation.read"
	POManage          Permission = "po.manage"
	POIssue           Permission = "po.issue"
	PORead            Permission = "po.read"
	ReceiptPost       Permission = "receipt.post"
	InvoiceEnter      Permission = "invoice.enter"
	InvoiceRead       Permission = "invoice.read"
	InvoiceAuthorize  Permission = "invoice.authorize"
	PaymentRecord     Permission = "payment.record"
)

// Reach is how far a permission extends.
type Reach string

// Reaches from narrowest to widest.
const (
	Own     Reach = "OWN"
	Project Reach = "PROJECT"
	Org     Reach = "ORG"
)

func (r Reach) width() int { return slices.Index([]Reach{Own, Project, Org}, r) }

// Role is one of the fixed roles.
type Role string

// The fixed roles.
const (
	TenantAdmin        Role = "tenant_admin"
	Requester          Role = "requester"
	ProjectManager     Role = "project_manager"
	ProcurementOfficer Role = "procurement_officer"
	Receiver           Role = "receiver"
	FinanceApprover    Role = "finance_approver"
	PaymentRecorder    Role = "payment_recorder"
	Auditor            Role = "auditor"
)

// Catalogue returns what each role may do. It mirrors docs/architecture/LLD.md section 7.
func Catalogue() map[Role]map[Permission]Reach {
	return map[Role]map[Permission]Reach{
		TenantAdmin: {
			MemberManage: Org, WorkflowManage: Org, ProjectManage: Org, ProjectRead: Org, AuditRead: Org,
		},
		Requester: {
			ProjectRead: Project, RequisitionCreate: Own, RequisitionSubmit: Own,
			RequisitionCancel: Own, RequisitionRead: Own,
		},
		ProjectManager: {
			ProjectRead: Project, BudgetRead: Project, BudgetAdjust: Project,
			RequisitionCreate: Own, RequisitionSubmit: Own, RequisitionCancel: Own,
			RequisitionRead: Project, ApprovalDecide: Project, PORead: Project, QuotationRead: Project,
		},
		ProcurementOfficer: {
			ProjectRead: Org, RequisitionRead: Org, SupplierManage: Org, SupplierRead: Org,
			QuotationManage: Org, QuotationRead: Org, POManage: Org, POIssue: Org, PORead: Org, InvoiceRead: Org,
		},
		Receiver: {ProjectRead: Project, PORead: Project, ReceiptPost: Project},
		FinanceApprover: {
			ProjectRead: Org, BudgetRead: Org, BudgetAdjust: Org, BudgetCreate: Org, BudgetApprove: Org,
			RequisitionRead: Org, ApprovalDecide: Org, SupplierRead: Org, QuotationRead: Org, PORead: Org,
			InvoiceEnter: Org, InvoiceRead: Org, InvoiceAuthorize: Org,
		},
		PaymentRecorder: {
			ProjectRead: Org, SupplierRead: Org, PORead: Org, InvoiceEnter: Org, InvoiceRead: Org, PaymentRecord: Org,
		},
		Auditor: {
			ProjectRead: Org, BudgetRead: Org, RequisitionRead: Org, SupplierRead: Org, QuotationRead: Org, PORead: Org,
			InvoiceRead: Org, AuditRead: Org,
		},
	}
}

// CheckCombination refuses roles that one person must not hold together.
func CheckCombination(roles []Role) error {
	has := func(role Role) bool { return slices.Contains(roles, role) }
	refuse := func(message string) error {
		return apperr.Invalid(apperr.Field{Field: "roles", Message: message})
	}
	switch {
	case len(roles) == 0:
		return refuse("must contain at least one role")
	case has(FinanceApprover) && has(PaymentRecorder):
		return refuse("finance_approver and payment_recorder must be held by different people")
	case has(Auditor) && len(roles) > 1:
		return refuse("auditor cannot be combined with another role")
	}
	return nil
}
