// Package numbering gives documents their numbers, for example PO-2027-000042.
package numbering

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"bureauflow/internal/platform/numbering/store"
)

// Document is a kind of document with its own sequence per organization and year.
type Document struct{ key, prefix string }

// The numbered documents.
var (
	Requisition   = Document{key: "REQUISITION", prefix: "PR"}
	PurchaseOrder = Document{key: "PURCHASE_ORDER", prefix: "PO"}
	GoodsReceipt  = Document{key: "GOODS_RECEIPT", prefix: "GR"}
)

// Next takes the next number. The counter stays locked until the transaction ends, so call
// it last; a rollback leaves no gap.
func Next(ctx context.Context, tx pgx.Tx, organizationID uuid.UUID, document Document) (string, error) {
	next, err := store.New(tx).NextNumber(ctx, store.NextNumberParams{DocumentType: document.key, OrganizationID: organizationID})
	if err != nil {
		return "", fmt.Errorf("take next %s number: %w", document.prefix, err)
	}
	return fmt.Sprintf("%s-%d-%06d", document.prefix, next.Year, next.LastValue), nil
}
