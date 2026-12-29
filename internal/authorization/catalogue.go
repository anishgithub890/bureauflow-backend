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
	MemberManage  Permission = "member.manage"
	ProjectManage Permission = "project.manage"
	ProjectRead   Permission = "project.read"
	AuditRead     Permission = "audit.read"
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
			MemberManage: Org, "workflow.manage": Org, ProjectManage: Org, ProjectRead: Org, AuditRead: Org,
		},
		Requester: {
			ProjectRead: Project, "requisition.create": Own, "requisition.submit": Own,
			"requisition.cancel": Own, "requisition.read": Own,
		},
		ProjectManager: {
			ProjectRead: Project, "budget.read": Project, "budget.adjust": Project,
			"requisition.create": Own, "requisition.submit": Own, "requisition.cancel": Own,
			"requisition.read": Project, "approval.decide": Project, "po.read": Project,
		},
		ProcurementOfficer: {
			ProjectRead: Org, "requisition.read": Org, "supplier.manage": Org, "quotation.manage": Org,
			"po.manage": Org, "po.issue": Org, "po.read": Org, "invoice.read": Org,
		},
		Receiver: {ProjectRead: Project, "po.read": Project, "receipt.post": Project},
		FinanceApprover: {
			ProjectRead: Org, "budget.read": Org, "budget.adjust": Org, "budget.create": Org, "budget.approve": Org,
			"requisition.read": Org, "approval.decide": Org, "po.read": Org,
			"invoice.enter": Org, "invoice.read": Org, "invoice.authorize": Org,
		},
		PaymentRecorder: {
			ProjectRead: Org, "po.read": Org, "invoice.enter": Org, "invoice.read": Org, "payment.record": Org,
		},
		Auditor: {
			ProjectRead: Org, "budget.read": Org, "requisition.read": Org, "po.read": Org,
			"invoice.read": Org, AuditRead: Org,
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
