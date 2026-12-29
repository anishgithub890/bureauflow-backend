-- Migration 10: approvals are found without reading every requisition.
-- +goose Up

-- The approval inbox reads the newest tasks first and stops when a page is full.
CREATE INDEX approval_tasks_list_idx ON approval_tasks (organization_id, created_at DESC, id DESC);

-- With row-level security on, PostgreSQL uses an index only for conditions it knows to be
-- harmless. COALESCE is not one of them, CASE is. Nothing else changed since migration 7.
CREATE OR REPLACE VIEW overdue_items WITH (security_invoker = true) AS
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
  JOIN requisitions r ON r.organization_id = i.organization_id AND r.id = CASE WHEN i.requisition_id IS NULL THEN po.requisition_id ELSE i.requisition_id END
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

-- +goose Down
CREATE OR REPLACE VIEW overdue_items WITH (security_invoker = true) AS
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
DROP INDEX approval_tasks_list_idx;
