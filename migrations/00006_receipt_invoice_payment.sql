-- +goose Up
-- Goods receipts, supplier invoices and payment records. Design: docs/architecture/DATABASE_DESIGN.md

-- Lines of receipts and invoices name their order as well as the order line, so the
-- foreign keys prove that both belong together.
ALTER TABLE purchase_order_lines ADD UNIQUE (organization_id, purchase_order_id, id);
ALTER TABLE purchase_orders ADD UNIQUE (organization_id, supplier_id, id);

-- ---------- receipts ----------
CREATE TABLE goods_receipts (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  purchase_order_id uuid NOT NULL,
  number text,                                   -- assigned on posting
  state text NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT','POSTED','REVERSED')),
  received_on date NOT NULL,
  delivery_note text NOT NULL DEFAULT '',
  remarks text NOT NULL DEFAULT '',
  received_by uuid NOT NULL REFERENCES users(id),
  posted_at timestamptz,
  reversal_reason text CHECK (length(btrim(reversal_reason)) > 0),
  reversed_by uuid REFERENCES users(id),
  reversed_at timestamptz,
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, purchase_order_id, id),
  UNIQUE (organization_id, number),
  FOREIGN KEY (organization_id, purchase_order_id) REFERENCES purchase_orders (organization_id, id),
  CHECK (num_nonnulls(number, posted_at) = CASE WHEN state = 'DRAFT' THEN 0 ELSE 2 END),
  CHECK (num_nonnulls(reversal_reason, reversed_by, reversed_at) = CASE WHEN state = 'REVERSED' THEN 3 ELSE 0 END)
);
CREATE INDEX goods_receipts_list_idx ON goods_receipts (organization_id, purchase_order_id, created_at DESC, id DESC);

CREATE TABLE goods_receipt_lines (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  purchase_order_id uuid NOT NULL,
  goods_receipt_id uuid NOT NULL,
  purchase_order_line_id uuid NOT NULL,
  accepted_qty numeric(14,3) NOT NULL CHECK (accepted_qty >= 0),
  rejected_qty numeric(14,3) NOT NULL CHECK (rejected_qty >= 0),
  rejection_reason text NOT NULL DEFAULT '',
  allocated_qty numeric(14,3) NOT NULL DEFAULT 0,   -- used by authorized invoices
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, purchase_order_line_id, id),
  UNIQUE (organization_id, goods_receipt_id, purchase_order_line_id),
  FOREIGN KEY (organization_id, purchase_order_id, goods_receipt_id) REFERENCES goods_receipts (organization_id, purchase_order_id, id),
  FOREIGN KEY (organization_id, purchase_order_id, purchase_order_line_id) REFERENCES purchase_order_lines (organization_id, purchase_order_id, id),
  CHECK (accepted_qty + rejected_qty > 0),
  CHECK (rejected_qty = 0 OR length(btrim(rejection_reason)) > 0),
  CHECK (allocated_qty BETWEEN 0 AND accepted_qty)
);

-- Append-only. An order can be short-closed again if a receipt is reversed afterwards.
CREATE TABLE po_short_closes (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  purchase_order_id uuid NOT NULL,
  reason text NOT NULL CHECK (length(btrim(reason)) > 0),
  actor_id uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  FOREIGN KEY (organization_id, purchase_order_id) REFERENCES purchase_orders (organization_id, id)
);
CREATE INDEX po_short_closes_order_idx ON po_short_closes (organization_id, purchase_order_id);

-- ---------- invoices ----------
CREATE TABLE invoices (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  purchase_order_id uuid NOT NULL,
  supplier_id uuid NOT NULL,
  supplier_number text NOT NULL CHECK (length(btrim(supplier_number)) BETWEEN 1 AND 100),
  -- the number without spaces or case, and the same with only letters and digits
  number_key text NOT NULL GENERATED ALWAYS AS (lower(regexp_replace(supplier_number, '\s', '', 'g'))) STORED,
  loose_key text NOT NULL GENERATED ALWAYS AS (lower(regexp_replace(supplier_number, '[^[:alnum:]]', '', 'g'))) STORED,
  invoice_date date NOT NULL,
  due_date date,
  state text NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT','MATCH_PENDING','MATCHED','EXCEPTION',
    'AUTHORIZED','PARTIALLY_PAID','PAID','VOIDED','REVERSED')),
  currency char(3) NOT NULL DEFAULT 'AED' CHECK (currency = 'AED'),
  stated_net_minor bigint NOT NULL CHECK (stated_net_minor >= 0),
  stated_tax_minor bigint NOT NULL CHECK (stated_tax_minor >= 0),
  stated_gross_minor bigint NOT NULL CHECK (stated_gross_minor >= 0),
  net_minor bigint NOT NULL CHECK (net_minor > 0),
  tax_minor bigint NOT NULL CHECK (tax_minor >= 0),
  gross_minor bigint NOT NULL,
  paid_minor bigint NOT NULL DEFAULT 0,
  entered_by uuid NOT NULL REFERENCES users(id),
  authorized_by uuid REFERENCES users(id),
  authorized_at timestamptz,
  reversal_reason text CHECK (length(btrim(reversal_reason)) > 0),   -- also for VOIDED
  reversed_by uuid REFERENCES users(id),
  reversed_at timestamptz,
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, purchase_order_id, id),
  -- the supplier is always the one of the order
  FOREIGN KEY (organization_id, supplier_id, purchase_order_id) REFERENCES purchase_orders (organization_id, supplier_id, id),
  CHECK (due_date >= invoice_date),
  CHECK (gross_minor = net_minor + tax_minor),
  CONSTRAINT invoice_paid_matches_state CHECK (CASE state WHEN 'PAID' THEN paid_minor = gross_minor
    WHEN 'PARTIALLY_PAID' THEN paid_minor > 0 AND paid_minor < gross_minor ELSE paid_minor = 0 END),
  CONSTRAINT invoice_authorized_by_another CHECK (authorized_by <> entered_by),
  CHECK (num_nonnulls(authorized_by, authorized_at) =
    CASE WHEN state IN ('AUTHORIZED','PARTIALLY_PAID','PAID','REVERSED') THEN 2 ELSE 0 END),
  CHECK (num_nonnulls(reversal_reason, reversed_by, reversed_at) = CASE WHEN state IN ('VOIDED','REVERSED') THEN 3 ELSE 0 END)
);
CREATE UNIQUE INDEX invoices_number_key ON invoices (organization_id, supplier_id, number_key)
  WHERE state NOT IN ('VOIDED','REVERSED');
CREATE INDEX invoices_list_idx ON invoices (organization_id, created_at DESC, id DESC);
CREATE INDEX invoices_order_idx ON invoices (organization_id, purchase_order_id);
CREATE INDEX invoices_loose_idx ON invoices (organization_id, supplier_id, loose_key);
CREATE INDEX invoices_same_total_idx ON invoices (organization_id, supplier_id, invoice_date, gross_minor);

CREATE TABLE invoice_lines (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  purchase_order_id uuid NOT NULL,
  invoice_id uuid NOT NULL,
  purchase_order_line_id uuid NOT NULL,
  position smallint NOT NULL CHECK (position > 0),
  quantity numeric(14,3) NOT NULL CHECK (quantity > 0),
  unit text NOT NULL CHECK (length(btrim(unit)) BETWEEN 1 AND 20),
  unit_price_minor bigint NOT NULL CHECK (unit_price_minor > 0),
  tax_rate_bps integer NOT NULL CHECK (tax_rate_bps BETWEEN 0 AND 10000),
  net_minor bigint NOT NULL,
  tax_minor bigint NOT NULL,
  gross_minor bigint NOT NULL CHECK (gross_minor > 0),
  committed_released_minor bigint NOT NULL DEFAULT 0 CHECK (committed_released_minor >= 0),  -- what a reversal restores
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, purchase_order_line_id, id),
  UNIQUE (organization_id, invoice_id, position),
  UNIQUE (organization_id, invoice_id, purchase_order_line_id),
  FOREIGN KEY (organization_id, purchase_order_id, invoice_id) REFERENCES invoices (organization_id, purchase_order_id, id),
  FOREIGN KEY (organization_id, purchase_order_id, purchase_order_line_id) REFERENCES purchase_order_lines (organization_id, purchase_order_id, id),
  CHECK (net_minor = round(quantity * unit_price_minor)),
  CHECK (tax_minor = round(net_minor::numeric * tax_rate_bps / 10000)),
  CHECK (gross_minor = net_minor + tax_minor)
);

-- Append-only: the result of every match with all its reasons.
CREATE TABLE invoice_matches (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  invoice_id uuid NOT NULL,
  result text NOT NULL CHECK (result IN ('MATCHED','EXCEPTION')),
  mismatches jsonb NOT NULL CHECK (jsonb_typeof(mismatches) = 'array'),
  run_by uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  FOREIGN KEY (organization_id, invoice_id) REFERENCES invoices (organization_id, id),
  CHECK ((result = 'MATCHED') = (mismatches = '[]'::jsonb))
);
CREATE INDEX invoice_matches_invoice_idx ON invoice_matches (organization_id, invoice_id, created_at DESC, id DESC);

-- Which received goods an authorized invoice pays for.
CREATE TABLE invoice_receipt_allocations (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  purchase_order_line_id uuid NOT NULL,
  invoice_line_id uuid NOT NULL,
  goods_receipt_line_id uuid NOT NULL,
  quantity numeric(14,3) NOT NULL CHECK (quantity > 0),
  created_at timestamptz NOT NULL DEFAULT now(),
  released_at timestamptz,
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, invoice_line_id, goods_receipt_line_id),
  FOREIGN KEY (organization_id, purchase_order_line_id, invoice_line_id) REFERENCES invoice_lines (organization_id, purchase_order_line_id, id),
  FOREIGN KEY (organization_id, purchase_order_line_id, goods_receipt_line_id) REFERENCES goods_receipt_lines (organization_id, purchase_order_line_id, id)
);
CREATE INDEX invoice_allocations_receipt_idx ON invoice_receipt_allocations (organization_id, goods_receipt_line_id);

-- ---------- payments ----------
CREATE TABLE payment_records (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  invoice_id uuid NOT NULL,
  state text NOT NULL DEFAULT 'RECORDED' CHECK (state IN ('RECORDED','REVERSED')),
  amount_minor bigint NOT NULL CHECK (amount_minor > 0),
  currency char(3) NOT NULL DEFAULT 'AED' CHECK (currency = 'AED'),
  paid_on date NOT NULL,
  reference text NOT NULL CHECK (length(btrim(reference)) BETWEEN 1 AND 100),
  reference_key text NOT NULL GENERATED ALWAYS AS (lower(regexp_replace(reference, '\s', '', 'g'))) STORED,
  recorded_by uuid NOT NULL REFERENCES users(id),
  reversal_reason text CHECK (length(btrim(reversal_reason)) > 0),
  reversed_by uuid REFERENCES users(id),
  reversed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  FOREIGN KEY (organization_id, invoice_id) REFERENCES invoices (organization_id, id),
  CHECK (num_nonnulls(reversal_reason, reversed_by, reversed_at) = CASE WHEN state = 'REVERSED' THEN 3 ELSE 0 END)
);
-- One bank transfer may pay several invoices, but counts once on each.
CREATE UNIQUE INDEX payments_reference_key ON payment_records (organization_id, invoice_id, reference_key) WHERE state = 'RECORDED';
CREATE INDEX payments_list_idx ON payment_records (organization_id, invoice_id, created_at DESC, id DESC);

-- ---------- guards ----------
-- +goose StatementBegin
CREATE FUNCTION app.guard_goods_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.state <> OLD.state AND (OLD.state, NEW.state) NOT IN (('DRAFT','POSTED'), ('POSTED','REVERSED')) THEN
    RAISE EXCEPTION 'invalid receipt transition % -> %', OLD.state, NEW.state USING ERRCODE = 'check_violation';
  END IF;
  IF OLD.state <> 'DRAFT' AND (NEW.number, NEW.received_on, NEW.delivery_note, NEW.remarks, NEW.posted_at)
     IS DISTINCT FROM (OLD.number, OLD.received_on, OLD.delivery_note, OLD.remarks, OLD.posted_at) THEN
    RAISE EXCEPTION 'a posted receipt is fixed' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;

CREATE FUNCTION app.guard_goods_receipt_lines() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent uuid := CASE WHEN TG_OP = 'DELETE' THEN OLD.goods_receipt_id ELSE NEW.goods_receipt_id END;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM goods_receipts WHERE id = parent AND state = 'DRAFT') THEN
    RAISE EXCEPTION 'receipt lines are editable only in DRAFT' USING ERRCODE = 'check_violation';
  END IF;
  RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END $$;

CREATE FUNCTION app.guard_invoice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.state <> OLD.state AND (OLD.state, NEW.state) NOT IN (
    ('DRAFT','MATCH_PENDING'), ('MATCH_PENDING','MATCHED'), ('MATCH_PENDING','EXCEPTION'),
    ('MATCHED','MATCH_PENDING'), ('EXCEPTION','MATCH_PENDING'), ('MATCHED','AUTHORIZED'),
    ('DRAFT','VOIDED'), ('MATCH_PENDING','VOIDED'), ('MATCHED','VOIDED'), ('EXCEPTION','VOIDED'),
    ('AUTHORIZED','PARTIALLY_PAID'), ('AUTHORIZED','PAID'), ('PARTIALLY_PAID','PAID'),
    ('PARTIALLY_PAID','AUTHORIZED'), ('PAID','PARTIALLY_PAID'), ('PAID','AUTHORIZED'), ('AUTHORIZED','REVERSED')) THEN
    RAISE EXCEPTION 'invalid invoice transition % -> %', OLD.state, NEW.state USING ERRCODE = 'check_violation';
  END IF;
  IF NEW.state NOT IN ('DRAFT','MATCH_PENDING') AND
     (NEW.supplier_number, NEW.invoice_date, NEW.due_date, NEW.stated_net_minor, NEW.stated_tax_minor,
      NEW.stated_gross_minor, NEW.net_minor, NEW.tax_minor, NEW.gross_minor) IS DISTINCT FROM
     (OLD.supplier_number, OLD.invoice_date, OLD.due_date, OLD.stated_net_minor, OLD.stated_tax_minor,
      OLD.stated_gross_minor, OLD.net_minor, OLD.tax_minor, OLD.gross_minor) THEN
    RAISE EXCEPTION 'a matched invoice is fixed' USING ERRCODE = 'check_violation';
  END IF;
  IF OLD.authorized_by IS NOT NULL AND (NEW.authorized_by, NEW.authorized_at) IS DISTINCT FROM (OLD.authorized_by, OLD.authorized_at) THEN
    RAISE EXCEPTION 'an authorization is fixed' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;

CREATE FUNCTION app.guard_invoice_lines() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent uuid := CASE WHEN TG_OP = 'DELETE' THEN OLD.invoice_id ELSE NEW.invoice_id END;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM invoices WHERE id = parent AND state IN ('DRAFT','MATCH_PENDING')) THEN
    RAISE EXCEPTION 'invoice lines are editable only before matching' USING ERRCODE = 'check_violation';
  END IF;
  RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END $$;

CREATE FUNCTION app.guard_reversal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'already reversed' USING ERRCODE = 'check_violation';
END $$;
-- +goose StatementEnd
CREATE TRIGGER goods_receipt_guard BEFORE UPDATE ON goods_receipts FOR EACH ROW EXECUTE FUNCTION app.guard_goods_receipt();
CREATE TRIGGER goods_receipt_lines_guard BEFORE INSERT OR DELETE ON goods_receipt_lines
  FOR EACH ROW EXECUTE FUNCTION app.guard_goods_receipt_lines();
CREATE TRIGGER invoice_guard BEFORE UPDATE ON invoices FOR EACH ROW EXECUTE FUNCTION app.guard_invoice();
CREATE TRIGGER invoice_lines_guard BEFORE INSERT OR DELETE ON invoice_lines
  FOR EACH ROW EXECUTE FUNCTION app.guard_invoice_lines();
CREATE TRIGGER payment_reversed_once BEFORE UPDATE ON payment_records
  FOR EACH ROW WHEN (OLD.state = 'REVERSED') EXECUTE FUNCTION app.guard_reversal();
CREATE TRIGGER allocation_released_once BEFORE UPDATE ON invoice_receipt_allocations
  FOR EACH ROW WHEN (OLD.released_at IS NOT NULL) EXECUTE FUNCTION app.guard_reversal();

-- ---------- ledger ----------
-- Earlier rounding can use up a commitment, so recognizing an invoice may release none.
-- A reversal is the exact opposite.
ALTER TABLE budget_movements DROP CONSTRAINT movement_shape;
ALTER TABLE budget_movements ADD CONSTRAINT movement_shape CHECK (CASE movement_type
  WHEN 'ALLOCATE' THEN allocated_delta <> 0 AND reserved_delta = 0 AND committed_delta = 0 AND spent_delta = 0
  WHEN 'RESERVE' THEN allocated_delta = 0 AND reserved_delta > 0 AND committed_delta = 0 AND spent_delta = 0
  WHEN 'RELEASE_RESERVATION' THEN allocated_delta = 0 AND reserved_delta < 0 AND committed_delta = 0 AND spent_delta = 0
  WHEN 'COMMIT' THEN allocated_delta = 0 AND reserved_delta < 0 AND committed_delta > 0 AND committed_delta <= -reserved_delta AND spent_delta = 0
  WHEN 'RELEASE_COMMITMENT' THEN allocated_delta = 0 AND reserved_delta = 0 AND committed_delta < 0 AND spent_delta = 0
  WHEN 'RECOGNIZE' THEN allocated_delta = 0 AND reserved_delta = 0 AND committed_delta <= 0 AND spent_delta > 0
  WHEN 'REVERSE_RECOGNITION' THEN allocated_delta = 0 AND reserved_delta = 0 AND committed_delta >= 0 AND spent_delta < 0
  ELSE false END);

-- Tenant isolation, as in migration 2.
-- +goose StatementBegin
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['goods_receipts', 'goods_receipt_lines', 'po_short_closes', 'invoices', 'invoice_lines',
    'invoice_matches', 'invoice_receipt_allocations', 'payment_records'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant ON %I TO bf_app, bf_worker
      USING (organization_id = app.current_org_id())
      WITH CHECK (organization_id = app.current_org_id())', t);
  END LOOP;
END $$;
-- +goose StatementEnd

-- Grants. Anything not listed is denied.
GRANT SELECT ON goods_receipts, goods_receipt_lines, po_short_closes, invoices, invoice_lines, invoice_matches,
  invoice_receipt_allocations, payment_records TO bf_app;
GRANT INSERT ON po_short_closes, invoice_matches TO bf_app;
GRANT INSERT (id, organization_id, purchase_order_id, received_on, delivery_note, remarks, received_by) ON goods_receipts TO bf_app;
GRANT INSERT (id, organization_id, purchase_order_id, goods_receipt_id, purchase_order_line_id, accepted_qty, rejected_qty,
  rejection_reason) ON goods_receipt_lines TO bf_app;
GRANT INSERT (id, organization_id, purchase_order_id, supplier_id, supplier_number, invoice_date, due_date, stated_net_minor,
  stated_tax_minor, stated_gross_minor, net_minor, tax_minor, gross_minor, entered_by) ON invoices TO bf_app;
GRANT INSERT (id, organization_id, purchase_order_id, invoice_id, purchase_order_line_id, position, quantity, unit,
  unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor) ON invoice_lines TO bf_app;
GRANT INSERT (id, organization_id, purchase_order_line_id, invoice_line_id, goods_receipt_line_id, quantity)
  ON invoice_receipt_allocations TO bf_app;
GRANT INSERT (id, organization_id, invoice_id, amount_minor, paid_on, reference, recorded_by) ON payment_records TO bf_app;
GRANT UPDATE (number, state, received_on, delivery_note, remarks, posted_at, reversal_reason, reversed_by, reversed_at,
  version, updated_at) ON goods_receipts TO bf_app;
GRANT UPDATE (allocated_qty) ON goods_receipt_lines TO bf_app;
GRANT UPDATE (supplier_number, invoice_date, due_date, state, stated_net_minor, stated_tax_minor, stated_gross_minor,
  net_minor, tax_minor, gross_minor, paid_minor, authorized_by, authorized_at, reversal_reason, reversed_by, reversed_at,
  version, updated_at) ON invoices TO bf_app;
GRANT UPDATE (committed_released_minor) ON invoice_lines TO bf_app;
GRANT UPDATE (released_at) ON invoice_receipt_allocations TO bf_app;
GRANT UPDATE (state, reversal_reason, reversed_by, reversed_at) ON payment_records TO bf_app;
GRANT DELETE ON goods_receipt_lines, invoice_lines TO bf_app;

-- +goose Down
-- Fails on purpose if invoices have been reversed: the ledger must not lose movements.
DROP TABLE payment_records, invoice_receipt_allocations, invoice_matches, invoice_lines, invoices, po_short_closes,
  goods_receipt_lines, goods_receipts;
DROP FUNCTION app.guard_goods_receipt(), app.guard_goods_receipt_lines(), app.guard_invoice(), app.guard_invoice_lines(),
  app.guard_reversal();
ALTER TABLE budget_movements DROP CONSTRAINT movement_shape;
ALTER TABLE budget_movements ADD CONSTRAINT movement_shape CHECK (CASE movement_type
  WHEN 'ALLOCATE' THEN allocated_delta <> 0 AND reserved_delta = 0 AND committed_delta = 0 AND spent_delta = 0
  WHEN 'RESERVE' THEN allocated_delta = 0 AND reserved_delta > 0 AND committed_delta = 0 AND spent_delta = 0
  WHEN 'RELEASE_RESERVATION' THEN allocated_delta = 0 AND reserved_delta < 0 AND committed_delta = 0 AND spent_delta = 0
  WHEN 'COMMIT' THEN allocated_delta = 0 AND reserved_delta < 0 AND committed_delta > 0 AND committed_delta <= -reserved_delta AND spent_delta = 0
  WHEN 'RELEASE_COMMITMENT' THEN allocated_delta = 0 AND reserved_delta = 0 AND committed_delta < 0 AND spent_delta = 0
  WHEN 'RECOGNIZE' THEN allocated_delta = 0 AND reserved_delta = 0 AND committed_delta < 0 AND spent_delta > 0
  ELSE false END);
ALTER TABLE purchase_orders DROP CONSTRAINT purchase_orders_organization_id_supplier_id_id_key;
ALTER TABLE purchase_order_lines DROP CONSTRAINT purchase_order_lines_organization_id_purchase_order_id_id_key;
