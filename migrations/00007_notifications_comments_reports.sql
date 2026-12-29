-- Migration 7: notifications with emails, comments, and what counts as late.
-- +goose Up

-- ---------- events ----------
-- Who caused an event, so that nobody is told about their own action. NULL = system.
ALTER TABLE outbox_events ADD COLUMN actor_id uuid DEFAULT app.current_user_id() REFERENCES users(id);

-- ---------- access of one member ----------
-- Whether an active member of the current tenant holds a permission for a project. Members
-- who hold it at any reach also have it for documents they own. The API applies the same
-- rule in Go; the worker needs it for people who are not making a request.
-- +goose StatementBegin
CREATE FUNCTION app.member_can(member uuid, permission text, project uuid, owner uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
  SELECT EXISTS (
    SELECT 1 FROM public.memberships m
    JOIN public.organizations o ON o.id = m.organization_id AND o.status = 'ACTIVE'
    JOIN public.member_roles mr ON mr.organization_id = m.organization_id AND mr.membership_id = m.id
    JOIN public.role_permissions rp ON rp.organization_id = mr.organization_id AND rp.role_id = mr.role_id
    WHERE m.organization_id = app.current_org_id() AND m.id = member AND m.status = 'ACTIVE'
      AND rp.permission_key = permission
      AND (rp.scope = 'ORG' OR m.user_id = owner OR (rp.scope = 'PROJECT' AND EXISTS (
        SELECT 1 FROM public.project_members pm WHERE pm.organization_id = m.organization_id
          AND pm.project_id = project AND pm.membership_id = m.id))))
$$;
-- +goose StatementEnd

-- ---------- notifications ----------
CREATE TABLE notifications (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  recipient_id uuid NOT NULL,
  kind text NOT NULL,
  subject_type text NOT NULL CHECK (subject_type IN ('REQUISITION','PURCHASE_ORDER','INVOICE','BUDGET')),
  subject_id uuid NOT NULL,
  title text NOT NULL CHECK (length(title) BETWEEN 1 AND 500),   -- never contains amounts
  dedupe_key text NOT NULL,
  read_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  -- one notification per cause and person, however often an event is processed
  CONSTRAINT notifications_once UNIQUE (organization_id, dedupe_key, recipient_id),
  FOREIGN KEY (organization_id, recipient_id) REFERENCES memberships (organization_id, user_id)
);
CREATE INDEX notifications_inbox_idx ON notifications (organization_id, recipient_id, created_at DESC, id DESC);
CREATE INDEX notifications_unread_idx ON notifications (organization_id, recipient_id) WHERE read_at IS NULL;

CREATE TABLE email_deliveries (
  notification_id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  -- SKIPPED: the recipient left before it was sent
  state text NOT NULL DEFAULT 'PENDING' CHECK (state IN ('PENDING','SENT','SKIPPED','DEAD')),
  attempts smallint NOT NULL DEFAULT 0,
  available_at timestamptz NOT NULL DEFAULT now(), -- next retry, or lease expiry while leased
  lease_token uuid,
  last_error text,
  created_at timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  FOREIGN KEY (organization_id, notification_id) REFERENCES notifications (organization_id, id)
);
CREATE INDEX email_deliveries_claim_idx ON email_deliveries (available_at, notification_id) WHERE state = 'PENDING';

-- ---------- comments ----------
CREATE TABLE comments (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  requisition_id uuid,
  purchase_order_id uuid,
  invoice_id uuid,
  body text NOT NULL CHECK (length(btrim(body)) BETWEEN 1 AND 2000),
  author_id uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  FOREIGN KEY (organization_id, requisition_id) REFERENCES requisitions (organization_id, id),
  FOREIGN KEY (organization_id, purchase_order_id) REFERENCES purchase_orders (organization_id, id),
  FOREIGN KEY (organization_id, invoice_id) REFERENCES invoices (organization_id, id),
  CONSTRAINT comment_one_subject CHECK (num_nonnulls(requisition_id, purchase_order_id, invoice_id) = 1)
);
CREATE INDEX comments_requisition_idx ON comments (organization_id, requisition_id, created_at DESC, id DESC) WHERE requisition_id IS NOT NULL;
CREATE INDEX comments_order_idx ON comments (organization_id, purchase_order_id, created_at DESC, id DESC) WHERE purchase_order_id IS NOT NULL;
CREATE INDEX comments_invoice_idx ON comments (organization_id, invoice_id, created_at DESC, id DESC) WHERE invoice_id IS NOT NULL;

-- ---------- what is late ----------
-- The one definition used by the dashboard, the report and the reminders. Days follow the
-- organization's time zone. security_invoker keeps row-level security working.
CREATE VIEW overdue_items WITH (security_invoker = true) AS
SELECT late.*, (now() AT TIME ZONE o.display_timezone)::date - late.due_date AS days_late
FROM (
  -- item_id is what waits: the approval task or the document. An approval may take two days.
  SELECT t.organization_id, 'APPROVAL'::text AS rule,
    CASE WHEN po.id IS NULL THEN 'REQUISITION' ELSE 'PURCHASE_ORDER' END::text AS subject_type,
    COALESCE(po.id, r.id) AS subject_id, t.id AS item_id, r.number AS requisition_number, po.number AS order_number,
    r.project_id, r.requester_id,
    (t.created_at AT TIME ZONE z.display_timezone)::date + 2 AS due_date
  FROM approval_tasks t
  JOIN organizations z ON z.id = t.organization_id
  JOIN workflow_instances i ON i.organization_id = t.organization_id AND i.id = t.workflow_instance_id
  LEFT JOIN purchase_orders po ON po.organization_id = i.organization_id AND po.id = i.purchase_order_id
  JOIN requisitions r ON r.organization_id = i.organization_id AND r.id = COALESCE(i.requisition_id, po.requisition_id)
  WHERE t.state = 'PENDING'
  UNION ALL
  -- approved but not ordered; issuing an order changes the state to ORDERED
  SELECT r.organization_id, 'REQUEST', 'REQUISITION', r.id, r.id, r.number, NULL, r.project_id, r.requester_id, r.required_date
  FROM requisitions r WHERE r.state = 'APPROVED'
  UNION ALL
  SELECT po.organization_id, 'DELIVERY', 'PURCHASE_ORDER', po.id, po.id, r.number, po.number, r.project_id, r.requester_id, po.delivery_date
  FROM purchase_orders po
  JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
  WHERE po.state IN ('ISSUED','PARTIALLY_RECEIVED')
) late
JOIN organizations o ON o.id = late.organization_id
WHERE late.due_date < (now() AT TIME ZONE o.display_timezone)::date;

-- ---------- row-level security and grants ----------
ALTER TABLE notifications ENABLE ROW LEVEL SECURITY;
ALTER TABLE notifications FORCE ROW LEVEL SECURITY;
ALTER TABLE email_deliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE email_deliveries FORCE ROW LEVEL SECURITY;
ALTER TABLE comments ENABLE ROW LEVEL SECURITY;
ALTER TABLE comments FORCE ROW LEVEL SECURITY;
-- Members see only their own notifications, even inside their tenant.
CREATE POLICY recipient ON notifications TO bf_app
  USING (organization_id = app.current_org_id() AND recipient_id = app.current_user_id())
  WITH CHECK (organization_id = app.current_org_id() AND recipient_id = app.current_user_id());
CREATE POLICY tenant ON notifications TO bf_worker
  USING (organization_id = app.current_org_id()) WITH CHECK (organization_id = app.current_org_id());
CREATE POLICY worker_claim ON email_deliveries TO bf_worker USING (true) WITH CHECK (true);
CREATE POLICY tenant ON comments TO bf_app
  USING (organization_id = app.current_org_id()) WITH CHECK (organization_id = app.current_org_id());

GRANT SELECT ON notifications, comments, overdue_items TO bf_app;
GRANT UPDATE (read_at) ON notifications TO bf_app;
GRANT INSERT (id, organization_id, requisition_id, purchase_order_id, invoice_id, body, author_id) ON comments TO bf_app;

GRANT SELECT ON notifications, email_deliveries, overdue_items TO bf_worker;
GRANT INSERT (id, organization_id, recipient_id, kind, subject_type, subject_id, title, dedupe_key) ON notifications TO bf_worker;
GRANT INSERT (notification_id, organization_id) ON email_deliveries TO bf_worker;
GRANT UPDATE (state, attempts, available_at, lease_token, last_error, finished_at) ON email_deliveries TO bf_worker;
-- The worker writes emails, so it can read no amounts, prices or free text at all.
GRANT SELECT ON approval_tasks, approval_task_candidates, workflow_instances, workflow_steps TO bf_worker;
GRANT SELECT (id, organization_id, number, project_id, requester_id, state, required_date) ON requisitions TO bf_worker;
GRANT SELECT (id, organization_id, number, requisition_id, state, delivery_date, created_by) ON purchase_orders TO bf_worker;
GRANT SELECT (id, organization_id, purchase_order_id) ON goods_receipts TO bf_worker;
GRANT SELECT (id, organization_id, purchase_order_id, supplier_number, entered_by) ON invoices TO bf_worker;
GRANT SELECT (id, organization_id, project_id, cost_category_id) ON budgets TO bf_worker;
GRANT SELECT (id, organization_id, budget_id, state, proposed_by) ON budget_adjustments TO bf_worker;

-- +goose Down
REVOKE SELECT ON approval_tasks, approval_task_candidates, workflow_instances, workflow_steps FROM bf_worker;
REVOKE SELECT (id, organization_id, number, project_id, requester_id, state, required_date) ON requisitions FROM bf_worker;
REVOKE SELECT (id, organization_id, number, requisition_id, state, delivery_date, created_by) ON purchase_orders FROM bf_worker;
REVOKE SELECT (id, organization_id, purchase_order_id) ON goods_receipts FROM bf_worker;
REVOKE SELECT (id, organization_id, purchase_order_id, supplier_number, entered_by) ON invoices FROM bf_worker;
REVOKE SELECT (id, organization_id, project_id, cost_category_id) ON budgets FROM bf_worker;
REVOKE SELECT (id, organization_id, budget_id, state, proposed_by) ON budget_adjustments FROM bf_worker;
DROP VIEW overdue_items;
DROP TABLE comments, email_deliveries, notifications;
DROP FUNCTION app.member_can(uuid, text, uuid, uuid);
ALTER TABLE outbox_events DROP COLUMN actor_id;
