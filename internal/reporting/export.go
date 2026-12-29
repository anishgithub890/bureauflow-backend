package reporting

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/audit"
	"bureauflow/internal/authorization"
	"bureauflow/internal/openapi"
	"bureauflow/internal/platform/apperr"
	"bureauflow/internal/platform/database"
	"bureauflow/internal/reporting/store"
)

const (
	// byteOrderMark tells spreadsheets that the file is UTF-8, so Arabic names stay readable.
	byteOrderMark = "\ufeff"
	// formulaSigns make a spreadsheet run a cell instead of showing it.
	formulaSigns  = "=+-@\t\r\n"
	filsPerDirham = 100
)

// ExportSpend returns the spend report as CSV and records who took it.
func (s *Service) ExportSpend(ctx context.Context, scope database.Scope, projectID *uuid.UUID) (file []byte, err error) {
	return s.export(ctx, scope, "spend", projectID, func(ctx context.Context, queries *store.Queries, actor authorization.Actor) ([][]string, error) {
		report, err := spend(ctx, queries, actor, projectID)
		if err != nil {
			return nil, err
		}
		rows := [][]string{{
			"Project code", "Project", "Cost category", "Allocated (AED)", "Reserved (AED)", "Committed (AED)", "Spent (AED)", "Available (AED)",
		}}
		for _, r := range report.Rows {
			rows = append(rows, []string{
				safe(r.ProjectCode), safe(r.ProjectName), safe(r.CostCategoryName),
				dirhams(r.AllocatedMinor), dirhams(r.ReservedMinor), dirhams(r.CommittedMinor), dirhams(r.SpentMinor), dirhams(r.AvailableMinor),
			})
		}
		return rows, nil
	})
}

// ExportOverdue returns the overdue report as CSV and records who took it.
func (s *Service) ExportOverdue(ctx context.Context, scope database.Scope, projectID *uuid.UUID) (file []byte, err error) {
	return s.export(ctx, scope, "overdue", projectID, func(ctx context.Context, queries *store.Queries, actor authorization.Actor) ([][]string, error) {
		report, err := overdue(ctx, queries, actor, projectID, maxRows+1)
		if err != nil {
			return nil, err
		}
		if report == (openapi.OverdueReport{}) {
			return nil, apperr.Forbidden("Your roles do not allow this action.")
		}
		rows := [][]string{{"Late", "Requisition", "Purchase order", "Project code", "Due date", "Days late"}}
		for _, group := range []struct {
			name    string
			section *openapi.OverdueSection
		}{{"Approval", report.Approvals}, {"Request", report.Requests}, {"Delivery", report.Deliveries}} {
			if group.section == nil {
				continue
			}
			for _, item := range group.section.Items {
				rows = append(rows, overdueRow(group.name, item))
			}
		}
		return rows, requireSize(len(rows) - 1)
	})
}

func overdueRow(kind string, item openapi.OverdueItem) []string {
	order := ""
	if item.OrderNumber != nil {
		order = *item.OrderNumber
	}
	return []string{
		kind, safe(item.RequisitionNumber), safe(order), safe(item.ProjectCode),
		item.DueDate.Format(time.DateOnly), strconv.Itoa(item.DaysLate),
	}
}

func (s *Service) export(
	ctx context.Context, scope database.Scope, name string, projectID *uuid.UUID,
	load func(ctx context.Context, queries *store.Queries, actor authorization.Actor) (rows [][]string, err error),
) (file []byte, err error) {
	err = s.run(ctx, scope, func(ctx context.Context, tx pgx.Tx, queries *store.Queries, actor authorization.Actor) error {
		rows, err := load(ctx, queries, actor)
		if err != nil {
			return err
		}
		if file, err = encode(rows); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{
			OrganizationID: scope.OrganizationID, ActorID: scope.UserID, Action: "report.export",
			EntityType: "report", EntityID: scope.OrganizationID,
			After: map[string]any{"report": name, "project_id": projectID, "rows": len(rows) - 1},
		})
	})
	return file, err
}

func encode(rows [][]string) ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteString(byteOrderMark)
	writer := csv.NewWriter(&buffer)
	writer.UseCRLF = true
	if err := writer.WriteAll(rows); err != nil {
		return nil, fmt.Errorf("write CSV: %w", err)
	}
	return buffer.Bytes(), nil
}

// safe keeps a spreadsheet from running text that a person typed as a formula.
func safe(text string) string {
	if text != "" && strings.ContainsRune(formulaSigns, rune(text[0])) {
		return "'" + text
	}
	return text
}

// dirhams writes a non-negative amount as a plain number, for example "3000.05".
func dirhams(minor int64) string {
	return fmt.Sprintf("%d.%02d", minor/filsPerDirham, minor%filsPerDirham)
}
