-- +goose Up
-- Budgets, requisitions, approvals, idempotency and events. Design: docs/architecture/DATABASE_DESIGN.md

CREATE TABLE budgets (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  project_id uuid NOT NULL,
  cost_category_id uuid NOT NULL,
  currency char(3) NOT NULL DEFAULT 'AED' CHECK (currency = 'AED'),
  allocated_minor bigint NOT NULL DEFAULT 0 CHECK (allocated_minor >= 0),
  reserved_minor  bigint NOT NULL DEFAULT 0 CHECK (reserved_minor  >= 0),
  committed_minor bigint NOT NULL DEFAULT 0 CHECK (committed_minor >= 0),
  spent_minor     bigint NOT NULL DEFAULT 0 CHECK (spent_minor     >= 0),
  is_active boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  CONSTRAINT budgets_one_per_category UNIQUE (organization_id, project_id, cost_category_id, currency),
  UNIQUE (organization_id, project_id, cost_category_id, id),
  FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id),
  FOREIGN KEY (organization_id, cost_category_id) REFERENCES cost_categories (organization_id, id),
  CONSTRAINT budget_not_overspent
    CHECK (allocated_minor - reserved_minor - committed_minor - spent_minor >= 0)
);

CREATE TABLE budget_adjustments (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  budget_id uuid NOT NULL,
  amount_minor bigint NOT NULL CHECK (amount_minor <> 0),
  reason text NOT NULL CHECK (length(btrim(reason)) > 0),
  state text NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING','APPROVED','REJECTED')),
  proposed_by uuid NOT NULL REFERENCES users(id),
  decided_by uuid REFERENCES users(id),
  decision_reason text,
  decided_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  FOREIGN KEY (organization_id, budget_id) REFERENCES budgets (organization_id, id),
  CHECK (decided_by IS NULL OR decided_by <> proposed_by),
  CHECK ((state = 'PENDING') = (decided_by IS NULL)),
  CHECK ((state = 'PENDING') = (decided_at IS NULL))
);

-- ---------- requisitions ----------
CREATE TABLE requisitions (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  number text,                                   -- assigned on submit
  project_id uuid NOT NULL,
  site_id uuid,
  cost_category_id uuid NOT NULL,
  budget_id uuid,                                -- resolved on submit
  requester_id uuid NOT NULL REFERENCES users(id),
  state text NOT NULL DEFAULT 'DRAFT'
    CHECK (state IN ('DRAFT','IN_REVIEW','APPROVED','ORDERED','REJECTED','CANCELLED')),
  required_date date NOT NULL,
  justification text NOT NULL,
  currency char(3) NOT NULL DEFAULT 'AED' CHECK (currency = 'AED'),
  net_minor bigint NOT NULL DEFAULT 0 CHECK (net_minor >= 0),
  tax_minor bigint NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
  gross_minor bigint NOT NULL DEFAULT 0,
  reserved_minor bigint NOT NULL DEFAULT 0 CHECK (reserved_minor >= 0), -- trigger-maintained
  submitted_at timestamptz,
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, budget_id, id),
  UNIQUE (organization_id, number),
  FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id),
  FOREIGN KEY (organization_id, project_id, site_id) REFERENCES sites (organization_id, project_id, id),
  FOREIGN KEY (organization_id, cost_category_id) REFERENCES cost_categories (organization_id, id),
  FOREIGN KEY (organization_id, project_id, cost_category_id, budget_id)
    REFERENCES budgets (organization_id, project_id, cost_category_id, id),
  CHECK (gross_minor = net_minor + tax_minor),
  CHECK (submitted_at IS NULL OR (number IS NOT NULL AND budget_id IS NOT NULL AND gross_minor > 0)),
  CHECK (state IN ('DRAFT','CANCELLED') OR submitted_at IS NOT NULL),
  -- so a movement must release or convert the reservation BEFORE the state changes
  CONSTRAINT requisition_no_stranded_reservation
    CHECK (state IN ('IN_REVIEW','APPROVED','DRAFT') OR reserved_minor = 0)
);
CREATE INDEX requisitions_list_idx ON requisitions (organization_id, state, created_at DESC, id DESC);
CREATE INDEX requisitions_project_idx ON requisitions (organization_id, project_id, created_at DESC, id DESC);
CREATE INDEX requisitions_requester_idx ON requisitions (organization_id, requester_id, created_at DESC, id DESC);

CREATE TABLE requisition_lines (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  requisition_id uuid NOT NULL,
  position smallint NOT NULL CHECK (position > 0),
  description text NOT NULL CHECK (length(btrim(description)) BETWEEN 1 AND 500),
  unit text NOT NULL CHECK (length(btrim(unit)) BETWEEN 1 AND 20),
  quantity numeric(14,3) NOT NULL CHECK (quantity > 0),
  unit_price_minor bigint NOT NULL CHECK (unit_price_minor > 0),
  tax_rate_bps integer NOT NULL CHECK (tax_rate_bps BETWEEN 0 AND 10000),
  net_minor bigint NOT NULL,
  tax_minor bigint NOT NULL,
  gross_minor bigint NOT NULL CHECK (gross_minor > 0),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, requisition_id, position),
  FOREIGN KEY (organization_id, requisition_id) REFERENCES requisitions (organization_id, id),
  -- numeric round() is half away from zero: the rule in ADR 0005
  CHECK (net_minor = round(quantity * unit_price_minor)),
  CHECK (tax_minor = round(net_minor::numeric * tax_rate_bps / 10000)),
  CHECK (gross_minor = net_minor + tax_minor)
);

-- ---------- budget ledger ----------
CREATE TABLE budget_movements (
  id uuid PRIMARY KEY,
  seq bigint GENERATED ALWAYS AS IDENTITY,
  organization_id uuid NOT NULL,
  budget_id uuid NOT NULL,
  movement_type text NOT NULL,
  source_type text NOT NULL,
  source_id uuid NOT NULL,
  requisition_id uuid,
  allocated_delta bigint NOT NULL DEFAULT 0,
  reserved_delta  bigint NOT NULL DEFAULT 0,
  committed_delta bigint NOT NULL DEFAULT 0,
  spent_delta     bigint NOT NULL DEFAULT 0,
  actor_id uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  CONSTRAINT movement_once UNIQUE (organization_id, source_type, source_id, movement_type),
  FOREIGN KEY (organization_id, budget_id) REFERENCES budgets (organization_id, id),
  FOREIGN KEY (organization_id, budget_id, requisition_id)
    REFERENCES requisitions (organization_id, budget_id, id),
  CONSTRAINT movement_source CHECK (source_type IN
    ('ADJUSTMENT','REQUISITION','QUOTE_SELECTION','PURCHASE_ORDER','SHORT_CLOSE','INVOICE')),
  CONSTRAINT movement_reservation_traced CHECK (reserved_delta = 0 OR requisition_id IS NOT NULL),
  CONSTRAINT movement_shape CHECK (CASE movement_type
    WHEN 'ALLOCATE' THEN allocated_delta <> 0 AND reserved_delta = 0 AND committed_delta = 0 AND spent_delta = 0
    WHEN 'RESERVE' THEN allocated_delta = 0 AND reserved_delta > 0 AND committed_delta = 0 AND spent_delta = 0
    WHEN 'RELEASE_RESERVATION' THEN allocated_delta = 0 AND reserved_delta < 0 AND committed_delta = 0 AND spent_delta = 0
    WHEN 'COMMIT' THEN allocated_delta = 0 AND reserved_delta < 0 AND committed_delta > 0 AND committed_delta <= -reserved_delta AND spent_delta = 0
    WHEN 'RELEASE_COMMITMENT' THEN allocated_delta = 0 AND reserved_delta = 0 AND committed_delta < 0 AND spent_delta = 0
    WHEN 'RECOGNIZE' THEN allocated_delta = 0 AND reserved_delta = 0 AND committed_delta < 0 AND spent_delta > 0
    ELSE false END)
);
CREATE INDEX budget_movements_budget_idx ON budget_movements (organization_id, budget_id, seq);
CREATE INDEX budget_movements_requisition_idx ON budget_movements (organization_id, requisition_id);

-- +goose StatementBegin
CREATE FUNCTION app.apply_budget_movement() RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
BEGIN
  UPDATE budgets SET
    allocated_minor = allocated_minor + NEW.allocated_delta,
    reserved_minor  = reserved_minor  + NEW.reserved_delta,
    committed_minor = committed_minor + NEW.committed_delta,
    spent_minor     = spent_minor     + NEW.spent_delta,
    updated_at = now()
  WHERE organization_id = NEW.organization_id AND id = NEW.budget_id;
  IF NEW.reserved_delta <> 0 THEN
    UPDATE requisitions SET reserved_minor = reserved_minor + NEW.reserved_delta
    WHERE organization_id = NEW.organization_id AND id = NEW.requisition_id;
  END IF;
  RETURN NULL;
END $$;
-- +goose StatementEnd
GRANT SELECT, UPDATE ON budgets, requisitions TO bf_definer;
ALTER FUNCTION app.apply_budget_movement() OWNER TO bf_definer;
CREATE TRIGGER budget_movement_applied AFTER INSERT ON budget_movements
  FOR EACH ROW EXECUTE FUNCTION app.apply_budget_movement();

-- ---------- state guards ----------
-- +goose StatementBegin
CREATE FUNCTION app.guard_requisition_state() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.state <> OLD.state AND (OLD.state, NEW.state) NOT IN (
    ('DRAFT','IN_REVIEW'), ('DRAFT','CANCELLED'),
    ('IN_REVIEW','APPROVED'), ('IN_REVIEW','REJECTED'), ('IN_REVIEW','CANCELLED'),
    ('APPROVED','ORDERED'), ('APPROVED','CANCELLED')) THEN
    RAISE EXCEPTION 'invalid requisition transition % -> %', OLD.state, NEW.state
      USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER requisition_state_guard BEFORE UPDATE OF state ON requisitions
  FOR EACH ROW EXECUTE FUNCTION app.guard_requisition_state();

-- +goose StatementBegin
CREATE FUNCTION app.guard_requisition_lines() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE parent uuid := CASE WHEN TG_OP = 'DELETE' THEN OLD.requisition_id ELSE NEW.requisition_id END;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM requisitions WHERE id = parent AND state = 'DRAFT') THEN
    RAISE EXCEPTION 'requisition lines are editable only in DRAFT' USING ERRCODE = 'check_violation';
  END IF;
  RETURN CASE WHEN TG_OP = 'DELETE' THEN OLD ELSE NEW END;
END $$;
-- +goose StatementEnd
-- Lines are replaced (delete + insert), never updated: bf_app has no UPDATE privilege.
CREATE TRIGGER requisition_lines_guard BEFORE INSERT OR DELETE ON requisition_lines
  FOR EACH ROW EXECUTE FUNCTION app.guard_requisition_lines();

-- ---------- approval workflow ----------
CREATE TABLE workflows (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  subject_type text NOT NULL CHECK (subject_type IN ('REQUISITION','PURCHASE_ORDER')),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, subject_type)
);

CREATE TABLE workflow_versions (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  workflow_id uuid NOT NULL,
  version integer NOT NULL CHECK (version > 0),
  created_by uuid REFERENCES users(id),           -- NULL = default added by a migration
  published_at timestamptz,
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, workflow_id, version),
  FOREIGN KEY (organization_id, workflow_id) REFERENCES workflows (organization_id, id)
);

CREATE TABLE workflow_steps (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  workflow_version_id uuid NOT NULL,
  position smallint NOT NULL CHECK (position > 0),
  name text NOT NULL,
  role_id uuid NOT NULL,
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, workflow_version_id, position),
  FOREIGN KEY (organization_id, workflow_version_id) REFERENCES workflow_versions (organization_id, id),
  FOREIGN KEY (organization_id, role_id) REFERENCES roles (organization_id, id)
);

-- +goose StatementBegin
CREATE FUNCTION app.guard_workflow_publish() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF OLD.published_at IS NOT NULL THEN
    RAISE EXCEPTION 'published workflow versions are immutable' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER workflow_version_guard BEFORE UPDATE ON workflow_versions
  FOR EACH ROW EXECUTE FUNCTION app.guard_workflow_publish();

-- +goose StatementBegin
CREATE FUNCTION app.guard_workflow_steps() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM workflow_versions
                 WHERE id = NEW.workflow_version_id AND published_at IS NULL) THEN
    RAISE EXCEPTION 'published workflow versions are immutable' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER workflow_steps_guard BEFORE INSERT ON workflow_steps
  FOR EACH ROW EXECUTE FUNCTION app.guard_workflow_steps();

-- Slice 4 adds purchase_order_id here, with CHECK (num_nonnulls(requisition_id, purchase_order_id) = 1).
CREATE TABLE workflow_instances (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  workflow_version_id uuid NOT NULL,
  requisition_id uuid NOT NULL,
  state text NOT NULL DEFAULT 'ACTIVE' CHECK (state IN ('ACTIVE','APPROVED','REJECTED','CANCELLED')),
  created_at timestamptz NOT NULL DEFAULT now(),
  completed_at timestamptz,
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, requisition_id),
  FOREIGN KEY (organization_id, workflow_version_id) REFERENCES workflow_versions (organization_id, id),
  FOREIGN KEY (organization_id, requisition_id) REFERENCES requisitions (organization_id, id)
);

CREATE TABLE approval_tasks (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  workflow_instance_id uuid NOT NULL,
  workflow_step_id uuid NOT NULL,
  state text NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING','APPROVED','REJECTED','CANCELLED')),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, workflow_instance_id, workflow_step_id),
  FOREIGN KEY (organization_id, workflow_instance_id) REFERENCES workflow_instances (organization_id, id),
  FOREIGN KEY (organization_id, workflow_step_id) REFERENCES workflow_steps (organization_id, id)
);
CREATE UNIQUE INDEX approval_tasks_one_active_idx
  ON approval_tasks (organization_id, workflow_instance_id) WHERE state = 'PENDING';

CREATE TABLE approval_task_candidates (
  organization_id uuid NOT NULL,
  approval_task_id uuid NOT NULL,
  membership_id uuid NOT NULL,
  PRIMARY KEY (organization_id, approval_task_id, membership_id),
  FOREIGN KEY (organization_id, approval_task_id) REFERENCES approval_tasks (organization_id, id),
  FOREIGN KEY (organization_id, membership_id) REFERENCES memberships (organization_id, id)
);
CREATE INDEX approval_task_candidates_inbox_idx
  ON approval_task_candidates (organization_id, membership_id, approval_task_id);

CREATE TABLE approval_actions (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  approval_task_id uuid NOT NULL,
  decision text NOT NULL CHECK (decision IN ('APPROVED','REJECTED')),
  reason text,
  actor_id uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, approval_task_id),    -- one decision per task
  FOREIGN KEY (organization_id, approval_task_id) REFERENCES approval_tasks (organization_id, id),
  CHECK (decision = 'APPROVED' OR length(btrim(coalesce(reason, ''))) > 0)
);

-- ---------- cross-cutting ----------
CREATE TABLE document_counters (
  organization_id uuid NOT NULL REFERENCES organizations(id),
  document_type text NOT NULL,
  year smallint NOT NULL,
  last_value bigint NOT NULL,
  PRIMARY KEY (organization_id, document_type, year)
);

CREATE TABLE idempotency_keys (
  organization_id uuid NOT NULL REFERENCES organizations(id),
  actor_id uuid NOT NULL REFERENCES users(id),
  operation text NOT NULL,
  key text NOT NULL CHECK (length(key) BETWEEN 8 AND 200),
  request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
  response jsonb,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (organization_id, actor_id, operation, key)
);
CREATE INDEX idempotency_keys_age_idx ON idempotency_keys (created_at);

CREATE TABLE outbox_events (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  event_type text NOT NULL,
  aggregate_id uuid NOT NULL,
  payload jsonb NOT NULL,
  correlation_id text NOT NULL,
  state text NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING','PROCESSED','DEAD')),
  attempts smallint NOT NULL DEFAULT 0,
  available_at timestamptz NOT NULL DEFAULT now(), -- next retry, or lease expiry while leased
  lease_token uuid,
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  processed_at timestamptz
);
CREATE INDEX outbox_events_claim_idx ON outbox_events (available_at, id) WHERE state = 'PENDING';

-- Organizations created before this migration get the default approval policies. FORCE is
-- lifted inside this transaction so that the owner can see all tenants, then restored.
ALTER TABLE organizations NO FORCE ROW LEVEL SECURITY;
ALTER TABLE roles NO FORCE ROW LEVEL SECURITY;
INSERT INTO workflows (id, organization_id, subject_type)
SELECT uuidv7(), o.id, s.subject_type FROM organizations o
CROSS JOIN (VALUES ('REQUISITION'), ('PURCHASE_ORDER')) s (subject_type);
INSERT INTO workflow_versions (id, organization_id, workflow_id, version)
SELECT uuidv7(), organization_id, id, 1 FROM workflows;
INSERT INTO workflow_steps (id, organization_id, workflow_version_id, position, name, role_id)
SELECT uuidv7(), w.organization_id, v.id, 1, d.name, r.id
FROM workflows w
JOIN workflow_versions v ON v.workflow_id = w.id
JOIN (VALUES ('REQUISITION', 'Project approval', 'project_manager'),
             ('PURCHASE_ORDER', 'Finance approval', 'finance_approver')) d (subject_type, name, role_key)
  ON d.subject_type = w.subject_type
JOIN roles r ON r.organization_id = w.organization_id AND r.key = d.role_key;
UPDATE workflow_versions SET published_at = now();
ALTER TABLE organizations FORCE ROW LEVEL SECURITY;
ALTER TABLE roles FORCE ROW LEVEL SECURITY;

-- Tenant isolation, as in migration 2.
-- +goose StatementBegin
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['budgets', 'budget_adjustments', 'requisitions', 'requisition_lines', 'budget_movements', 'workflows', 'workflow_versions', 'workflow_steps', 'workflow_instances', 'approval_tasks', 'approval_task_candidates', 'approval_actions', 'document_counters', 'idempotency_keys', 'outbox_events'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant ON %I TO bf_app, bf_worker
      USING (organization_id = app.current_org_id())
      WITH CHECK (organization_id = app.current_org_id())', t);
  END LOOP;
END $$;
-- +goose StatementEnd
-- The worker claims events across tenants, then processes each inside its own tenant.
CREATE POLICY worker_claim ON outbox_events TO bf_worker USING (true) WITH CHECK (true);
-- It may see and delete only idempotency keys that have expired.
CREATE POLICY worker_cleanup ON idempotency_keys TO bf_worker USING (created_at < now() - interval '7 days');

-- Grants. Anything not listed is denied. Balances and reserved amounts are never granted:
-- only the ledger trigger writes them.
GRANT SELECT ON budgets, budget_adjustments, requisitions, requisition_lines, budget_movements, workflows, workflow_versions, workflow_steps, workflow_instances, approval_tasks, approval_task_candidates, approval_actions, document_counters, idempotency_keys, outbox_events TO bf_app;
GRANT INSERT ON budget_adjustments, budget_movements, requisition_lines, workflows, workflow_versions, workflow_steps,
  workflow_instances, approval_tasks, approval_task_candidates, approval_actions, document_counters,
  idempotency_keys, outbox_events TO bf_app;
GRANT INSERT (id, organization_id, project_id, cost_category_id, currency) ON budgets TO bf_app;
GRANT INSERT (id, organization_id, project_id, site_id, cost_category_id, requester_id,
  required_date, justification, currency, net_minor, tax_minor, gross_minor) ON requisitions TO bf_app;
GRANT UPDATE (is_active) ON budgets TO bf_app; -- also what permits SELECT ... FOR NO KEY UPDATE
GRANT UPDATE (state, decided_by, decision_reason, decided_at) ON budget_adjustments TO bf_app;
GRANT UPDATE (number, project_id, site_id, cost_category_id, budget_id, state, required_date,
  justification, net_minor, tax_minor, gross_minor, submitted_at, version, updated_at) ON requisitions TO bf_app;
GRANT UPDATE (published_at) ON workflow_versions TO bf_app;
GRANT UPDATE (state, completed_at) ON workflow_instances TO bf_app;
GRANT UPDATE (state) ON approval_tasks TO bf_app;
GRANT UPDATE (last_value) ON document_counters TO bf_app;
GRANT UPDATE (response) ON idempotency_keys TO bf_app;
GRANT DELETE ON requisition_lines, approval_task_candidates TO bf_app;
GRANT SELECT, DELETE ON outbox_events TO bf_worker;
GRANT UPDATE (state, attempts, available_at, lease_token, last_error, processed_at) ON outbox_events TO bf_worker;
GRANT SELECT (created_at), DELETE ON idempotency_keys TO bf_worker;

-- +goose Down
DROP TABLE outbox_events, idempotency_keys, document_counters, approval_actions, approval_task_candidates, approval_tasks, workflow_instances, workflow_steps, workflow_versions, workflows, budget_movements, requisition_lines, requisitions, budget_adjustments, budgets;
DROP FUNCTION app.apply_budget_movement(), app.guard_requisition_state(), app.guard_requisition_lines(),
  app.guard_workflow_publish(), app.guard_workflow_steps();
