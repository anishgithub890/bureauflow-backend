-- +goose Up
-- Suppliers, quotations and purchase orders. Design: docs/architecture/DATABASE_DESIGN.md

-- What an issued order prints about the buyer. The tax number is text only; nothing
-- checks or claims that it is valid.
ALTER TABLE organizations
  ADD COLUMN legal_name text NOT NULL DEFAULT '' CHECK (length(legal_name) <= 200),
  ADD COLUMN address text NOT NULL DEFAULT '' CHECK (length(address) <= 500),
  ADD COLUMN tax_number text NOT NULL DEFAULT '' CHECK (length(tax_number) <= 50),
  ADD COLUMN version integer NOT NULL DEFAULT 1;

CREATE TABLE suppliers (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  code text NOT NULL CHECK (length(code) BETWEEN 1 AND 30),
  name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 200),
  -- finds the same name written with other spacing or case
  name_key text NOT NULL GENERATED ALWAYS AS (lower(regexp_replace(btrim(name), '\s+', ' ', 'g'))) STORED,
  contact_name text NOT NULL DEFAULT '',
  email text NOT NULL DEFAULT '',
  phone text NOT NULL DEFAULT '',
  address text NOT NULL DEFAULT '',
  tax_number text NOT NULL DEFAULT '',
  payment_terms text NOT NULL DEFAULT '',
  is_active boolean NOT NULL DEFAULT true,
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  CONSTRAINT suppliers_name_key UNIQUE (organization_id, name_key)
);
CREATE UNIQUE INDEX suppliers_code_key ON suppliers (organization_id, lower(code));
CREATE INDEX suppliers_list_idx ON suppliers (organization_id, created_at DESC, id DESC);

-- ---------- quotations ----------
CREATE TABLE quotations (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  requisition_id uuid NOT NULL,
  supplier_id uuid NOT NULL,
  reference text NOT NULL DEFAULT '',            -- the supplier's own number
  state text NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT','RECORDED','SELECTED','NOT_SELECTED')),
  valid_until date,
  delivery_date date,
  terms text NOT NULL DEFAULT '',
  currency char(3) NOT NULL DEFAULT 'AED' CHECK (currency = 'AED'),
  net_minor bigint NOT NULL DEFAULT 0 CHECK (net_minor >= 0),
  tax_minor bigint NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
  gross_minor bigint NOT NULL DEFAULT 0,
  created_by uuid NOT NULL REFERENCES users(id),
  recorded_at timestamptz,
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, requisition_id, id),
  FOREIGN KEY (organization_id, requisition_id) REFERENCES requisitions (organization_id, id),
  FOREIGN KEY (organization_id, supplier_id) REFERENCES suppliers (organization_id, id),
  CHECK (gross_minor = net_minor + tax_minor),
  CHECK ((state = 'DRAFT') = (recorded_at IS NULL)),
  CHECK (state = 'DRAFT' OR gross_minor > 0)
);
CREATE UNIQUE INDEX quotations_one_selected_idx ON quotations (organization_id, requisition_id) WHERE state = 'SELECTED';
CREATE INDEX quotations_list_idx ON quotations (organization_id, requisition_id, created_at DESC, id DESC);

CREATE TABLE quotation_lines (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  quotation_id uuid NOT NULL,
  position smallint NOT NULL CHECK (position > 0),
  kind text NOT NULL CHECK (kind IN ('GOODS','CHARGE')),
  requisition_line_id uuid,
  description text NOT NULL CHECK (length(btrim(description)) BETWEEN 1 AND 500),
  unit text NOT NULL CHECK (length(btrim(unit)) BETWEEN 1 AND 20),
  quantity numeric(14,3) NOT NULL CHECK (quantity > 0),
  unit_price_minor bigint NOT NULL CHECK (unit_price_minor > 0),
  tax_rate_bps integer NOT NULL CHECK (tax_rate_bps BETWEEN 0 AND 10000),
  net_minor bigint NOT NULL,
  tax_minor bigint NOT NULL,
  gross_minor bigint NOT NULL CHECK (gross_minor > 0),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, quotation_id, position),
  UNIQUE (organization_id, quotation_id, requisition_line_id),
  FOREIGN KEY (organization_id, quotation_id) REFERENCES quotations (organization_id, id),
  FOREIGN KEY (organization_id, requisition_line_id) REFERENCES requisition_lines (organization_id, id),
  -- ADR 0016: a charge is one lot and answers no requisition line
  CHECK ((kind = 'GOODS') = (requisition_line_id IS NOT NULL)),
  CHECK (kind = 'GOODS' OR (quantity = 1 AND unit = 'lot')),
  CHECK (net_minor = round(quantity * unit_price_minor)),
  CHECK (tax_minor = round(net_minor::numeric * tax_rate_bps / 10000)),
  CHECK (gross_minor = net_minor + tax_minor)
);

-- Append-only: every choice and its reason stays on record.
CREATE TABLE quotation_selections (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  requisition_id uuid NOT NULL,
  quotation_id uuid NOT NULL,
  reason text NOT NULL CHECK (length(btrim(reason)) > 0),
  selected_by uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, requisition_id, id),
  FOREIGN KEY (organization_id, requisition_id, quotation_id) REFERENCES quotations (organization_id, requisition_id, id)
);
CREATE INDEX quotation_selections_quotation_idx ON quotation_selections (organization_id, quotation_id, created_at DESC, id DESC);

-- ---------- purchase orders ----------
CREATE TABLE purchase_orders (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  requisition_id uuid NOT NULL,
  selection_id uuid NOT NULL,
  supplier_id uuid NOT NULL,
  budget_id uuid NOT NULL,
  number text,                                   -- assigned on issue
  state text NOT NULL DEFAULT 'DRAFT' CHECK (state IN ('DRAFT','PENDING_APPROVAL','APPROVED','ISSUED',
    'PARTIALLY_RECEIVED','RECEIVED','CLOSED','CANCELLED')),
  delivery_date date,
  delivery_address text NOT NULL DEFAULT '',
  notes text NOT NULL DEFAULT '',
  currency char(3) NOT NULL DEFAULT 'AED' CHECK (currency = 'AED'),
  net_minor bigint NOT NULL CHECK (net_minor >= 0),
  tax_minor bigint NOT NULL CHECK (tax_minor >= 0),
  gross_minor bigint NOT NULL CHECK (gross_minor > 0),
  created_by uuid NOT NULL REFERENCES users(id),
  issued_by uuid REFERENCES users(id),
  issued_at timestamptz,
  issued_details jsonb,                          -- buyer and supplier as printed on the order
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, number),
  FOREIGN KEY (organization_id, budget_id, requisition_id) REFERENCES requisitions (organization_id, budget_id, id),
  FOREIGN KEY (organization_id, requisition_id, selection_id) REFERENCES quotation_selections (organization_id, requisition_id, id),
  FOREIGN KEY (organization_id, supplier_id) REFERENCES suppliers (organization_id, id),
  CHECK (gross_minor = net_minor + tax_minor),
  CHECK (state IN ('DRAFT','CANCELLED') OR delivery_date IS NOT NULL),
  CHECK (num_nonnulls(number, issued_by, issued_at, issued_details) IN (0, 4)),
  CHECK (CASE WHEN state IN ('DRAFT','PENDING_APPROVAL','APPROVED') THEN number IS NULL
              WHEN state = 'CANCELLED' THEN true ELSE number IS NOT NULL END)
);
CREATE UNIQUE INDEX purchase_orders_one_live_idx ON purchase_orders (organization_id, requisition_id) WHERE state <> 'CANCELLED';
CREATE INDEX purchase_orders_list_idx ON purchase_orders (organization_id, created_at DESC, id DESC);
CREATE INDEX purchase_orders_supplier_idx ON purchase_orders (organization_id, supplier_id, created_at DESC, id DESC);

CREATE TABLE purchase_order_lines (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  purchase_order_id uuid NOT NULL,
  position smallint NOT NULL CHECK (position > 0),
  kind text NOT NULL CHECK (kind IN ('GOODS','CHARGE')),
  requisition_line_id uuid,
  description text NOT NULL,
  unit text NOT NULL,
  quantity numeric(14,3) NOT NULL CHECK (quantity > 0),
  unit_price_minor bigint NOT NULL CHECK (unit_price_minor > 0),
  tax_rate_bps integer NOT NULL CHECK (tax_rate_bps BETWEEN 0 AND 10000),
  net_minor bigint NOT NULL,
  tax_minor bigint NOT NULL,
  gross_minor bigint NOT NULL CHECK (gross_minor > 0),
  accepted_qty numeric(14,3) NOT NULL DEFAULT 0 CHECK (accepted_qty >= 0),
  short_closed_qty numeric(14,3) NOT NULL DEFAULT 0 CHECK (short_closed_qty >= 0),
  invoiced_qty numeric(14,3) NOT NULL DEFAULT 0 CHECK (invoiced_qty >= 0),
  committed_minor bigint NOT NULL DEFAULT 0 CHECK (committed_minor BETWEEN 0 AND gross_minor),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, purchase_order_id, position),
  FOREIGN KEY (organization_id, purchase_order_id) REFERENCES purchase_orders (organization_id, id),
  FOREIGN KEY (organization_id, requisition_line_id) REFERENCES requisition_lines (organization_id, id),
  CHECK (accepted_qty + short_closed_qty <= quantity),
  CHECK (invoiced_qty <= accepted_qty),
  CHECK (net_minor = round(quantity * unit_price_minor)),
  CHECK (tax_minor = round(net_minor::numeric * tax_rate_bps / 10000)),
  CHECK (gross_minor = net_minor + tax_minor)
);

-- ---------- guards ----------
-- +goose StatementBegin
CREATE FUNCTION app.guard_quotation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.state <> OLD.state AND (OLD.state, NEW.state) NOT IN (
    ('DRAFT','RECORDED'), ('RECORDED','SELECTED'), ('SELECTED','NOT_SELECTED'), ('NOT_SELECTED','SELECTED')) THEN
    RAISE EXCEPTION 'invalid quotation transition % -> %', OLD.state, NEW.state USING ERRCODE = 'check_violation';
  END IF;
  IF OLD.state <> 'DRAFT' AND (NEW.supplier_id, NEW.reference, NEW.valid_until, NEW.delivery_date, NEW.terms,
      NEW.net_minor, NEW.tax_minor, NEW.gross_minor, NEW.recorded_at) IS DISTINCT FROM
     (OLD.supplier_id, OLD.reference, OLD.valid_until, OLD.delivery_date, OLD.terms,
      OLD.net_minor, OLD.tax_minor, OLD.gross_minor, OLD.recorded_at) THEN
    RAISE EXCEPTION 'a recorded quotation is fixed' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER quotation_guard BEFORE UPDATE ON quotations FOR EACH ROW EXECUTE FUNCTION app.guard_quotation();

-- +goose StatementBegin
CREATE FUNCTION app.guard_quotation_lines() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent uuid := CASE WHEN TG_OP = 'DELETE' THEN OLD.quotation_id ELSE NEW.quotation_id END;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM quotations WHERE id = parent AND state = 'DRAFT') THEN
    RAISE EXCEPTION 'quotation lines are editable only in DRAFT' USING ERRCODE = 'check_violation';
  END IF;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  IF NEW.kind = 'GOODS' AND NOT EXISTS (
    SELECT 1 FROM quotations q JOIN requisition_lines l ON l.requisition_id = q.requisition_id
    WHERE q.id = parent AND l.id = NEW.requisition_line_id AND l.quantity = NEW.quantity AND l.unit = NEW.unit) THEN
    RAISE EXCEPTION 'goods must copy a line of the requisition' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER quotation_lines_guard BEFORE INSERT OR DELETE ON quotation_lines
  FOR EACH ROW EXECUTE FUNCTION app.guard_quotation_lines();

-- +goose StatementBegin
CREATE FUNCTION app.guard_purchase_order() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.state <> OLD.state AND (OLD.state, NEW.state) NOT IN (
    ('DRAFT','PENDING_APPROVAL'), ('PENDING_APPROVAL','DRAFT'), ('PENDING_APPROVAL','APPROVED'), ('APPROVED','ISSUED'),
    ('ISSUED','PARTIALLY_RECEIVED'), ('ISSUED','RECEIVED'), ('PARTIALLY_RECEIVED','RECEIVED'),
    ('PARTIALLY_RECEIVED','ISSUED'), ('RECEIVED','PARTIALLY_RECEIVED'), ('RECEIVED','ISSUED'),
    ('RECEIVED','CLOSED'), ('CLOSED','RECEIVED'),
    ('DRAFT','CANCELLED'), ('PENDING_APPROVAL','CANCELLED'), ('APPROVED','CANCELLED'), ('ISSUED','CANCELLED')) THEN
    RAISE EXCEPTION 'invalid purchase order transition % -> %', OLD.state, NEW.state USING ERRCODE = 'check_violation';
  END IF;
  IF OLD.state <> 'DRAFT' AND (NEW.delivery_date, NEW.delivery_address, NEW.notes)
     IS DISTINCT FROM (OLD.delivery_date, OLD.delivery_address, OLD.notes) THEN
    RAISE EXCEPTION 'a purchase order is editable only in DRAFT' USING ERRCODE = 'check_violation';
  END IF;
  IF OLD.number IS NOT NULL AND (NEW.number, NEW.issued_by, NEW.issued_at, NEW.issued_details)
     IS DISTINCT FROM (OLD.number, OLD.issued_by, OLD.issued_at, OLD.issued_details) THEN
    RAISE EXCEPTION 'an issued purchase order is fixed' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER purchase_order_guard BEFORE UPDATE ON purchase_orders
  FOR EACH ROW EXECUTE FUNCTION app.guard_purchase_order();

-- +goose StatementBegin
CREATE FUNCTION app.guard_purchase_order_lines() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM purchase_orders WHERE id = NEW.purchase_order_id AND state = 'DRAFT') THEN
    RAISE EXCEPTION 'purchase order lines are added only in DRAFT' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER purchase_order_lines_guard BEFORE INSERT ON purchase_order_lines
  FOR EACH ROW EXECUTE FUNCTION app.guard_purchase_order_lines();

-- ---------- approvals of orders ----------
-- A requisition has one approval ever. An order may be rejected and submitted again, so it
-- has at most one that is running.
ALTER TABLE workflow_instances
  ALTER COLUMN requisition_id DROP NOT NULL,
  ADD COLUMN purchase_order_id uuid,
  ADD FOREIGN KEY (organization_id, purchase_order_id) REFERENCES purchase_orders (organization_id, id),
  ADD CONSTRAINT workflow_instance_one_subject CHECK (num_nonnulls(requisition_id, purchase_order_id) = 1);
CREATE UNIQUE INDEX workflow_instances_one_active_order_idx
  ON workflow_instances (organization_id, purchase_order_id) WHERE state = 'ACTIVE';
CREATE INDEX workflow_instances_order_idx ON workflow_instances (organization_id, purchase_order_id);

-- New read permissions for the roles of organizations that already exist. FORCE is lifted
-- inside this transaction so that the owner can see all tenants, then restored.
INSERT INTO permissions (key) VALUES ('supplier.read'), ('quotation.read');
ALTER TABLE roles NO FORCE ROW LEVEL SECURITY;
ALTER TABLE role_permissions NO FORCE ROW LEVEL SECURITY;
INSERT INTO role_permissions (organization_id, role_id, permission_key, scope)
SELECT r.organization_id, r.id, g.permission_key, g.scope
FROM roles r JOIN (VALUES
  ('procurement_officer', 'supplier.read', 'ORG'), ('finance_approver', 'supplier.read', 'ORG'),
  ('payment_recorder', 'supplier.read', 'ORG'), ('auditor', 'supplier.read', 'ORG'),
  ('procurement_officer', 'quotation.read', 'ORG'), ('finance_approver', 'quotation.read', 'ORG'),
  ('auditor', 'quotation.read', 'ORG'), ('project_manager', 'quotation.read', 'PROJECT')
) g (role_key, permission_key, scope) ON g.role_key = r.key;
ALTER TABLE roles FORCE ROW LEVEL SECURITY;
ALTER TABLE role_permissions FORCE ROW LEVEL SECURITY;

-- Tenant isolation, as in migration 2.
-- +goose StatementBegin
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['suppliers', 'quotations', 'quotation_lines', 'quotation_selections', 'purchase_orders', 'purchase_order_lines'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant ON %I TO bf_app, bf_worker
      USING (organization_id = app.current_org_id())
      WITH CHECK (organization_id = app.current_org_id())', t);
  END LOOP;
END $$;
-- +goose StatementEnd

-- Grants. Anything not listed is denied. Order lines keep their terms forever; only the
-- counters may change.
GRANT SELECT ON suppliers, quotations, quotation_lines, quotation_selections, purchase_orders, purchase_order_lines TO bf_app;
GRANT INSERT ON quotation_lines, quotation_selections TO bf_app;
GRANT INSERT (id, organization_id, code, name, contact_name, email, phone, address, tax_number, payment_terms) ON suppliers TO bf_app;
GRANT INSERT (id, organization_id, requisition_id, supplier_id, reference, valid_until, delivery_date, terms,
  net_minor, tax_minor, gross_minor, created_by) ON quotations TO bf_app;
GRANT INSERT (id, organization_id, requisition_id, selection_id, supplier_id, budget_id, delivery_date,
  delivery_address, notes, net_minor, tax_minor, gross_minor, created_by) ON purchase_orders TO bf_app;
GRANT INSERT (id, organization_id, purchase_order_id, position, kind, requisition_line_id, description, unit, quantity,
  unit_price_minor, tax_rate_bps, net_minor, tax_minor, gross_minor) ON purchase_order_lines TO bf_app;
GRANT UPDATE (legal_name, address, tax_number, version) ON organizations TO bf_app;
GRANT UPDATE (name, contact_name, email, phone, address, tax_number, payment_terms, is_active, version, updated_at) ON suppliers TO bf_app;
GRANT UPDATE (supplier_id, reference, state, valid_until, delivery_date, terms, net_minor, tax_minor, gross_minor,
  recorded_at, version, updated_at) ON quotations TO bf_app;
GRANT UPDATE (number, state, delivery_date, delivery_address, notes, issued_by, issued_at, issued_details,
  version, updated_at) ON purchase_orders TO bf_app;
GRANT UPDATE (accepted_qty, short_closed_qty, invoiced_qty, committed_minor) ON purchase_order_lines TO bf_app;
GRANT DELETE ON quotation_lines TO bf_app;

-- +goose Down
-- Fails on purpose if orders have been approved: their history must not be dropped silently.
ALTER TABLE workflow_instances
  DROP CONSTRAINT workflow_instance_one_subject, DROP COLUMN purchase_order_id, ALTER COLUMN requisition_id SET NOT NULL;
DROP TABLE purchase_order_lines, purchase_orders, quotation_selections, quotation_lines, quotations, suppliers;
DROP FUNCTION app.guard_quotation(), app.guard_quotation_lines(), app.guard_purchase_order(), app.guard_purchase_order_lines();
ALTER TABLE organizations DROP COLUMN legal_name, DROP COLUMN address, DROP COLUMN tax_number, DROP COLUMN version;
ALTER TABLE role_permissions NO FORCE ROW LEVEL SECURITY;
DELETE FROM role_permissions WHERE permission_key IN ('supplier.read', 'quotation.read');
ALTER TABLE role_permissions FORCE ROW LEVEL SECURITY;
DELETE FROM permissions WHERE key IN ('supplier.read', 'quotation.read');
