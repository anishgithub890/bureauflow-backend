-- name: RequisitionSubject :one
SELECT number, project_id, requester_id FROM requisitions WHERE organization_id = @organization_id AND id = @id;

-- name: OrderSubject :one
SELECT po.number, po.created_by, po.requisition_id, r.number AS requisition_number, r.project_id, r.requester_id
FROM purchase_orders po JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
WHERE po.organization_id = @organization_id AND po.id = @id;

-- name: OrderOfReceipt :one
SELECT purchase_order_id FROM goods_receipts WHERE organization_id = @organization_id AND id = @id;

-- name: InvoiceSubject :one
SELECT i.supplier_number, i.entered_by, po.number AS order_number, r.project_id
FROM invoices i
JOIN purchase_orders po ON po.organization_id = i.organization_id AND po.id = i.purchase_order_id
JOIN requisitions r ON r.organization_id = po.organization_id AND r.id = po.requisition_id
WHERE i.organization_id = @organization_id AND i.id = @id;

-- name: AdjustmentSubject :one
SELECT a.budget_id, a.state, a.proposed_by, b.project_id, p.code AS project_code, c.name AS category_name
FROM budget_adjustments a
JOIN budgets b ON b.organization_id = a.organization_id AND b.id = a.budget_id
JOIN projects p ON p.organization_id = b.organization_id AND p.id = b.project_id
JOIN cost_categories c ON c.organization_id = b.organization_id AND c.id = b.cost_category_id
WHERE a.organization_id = @organization_id AND a.id = @id;

-- name: OpenTask :one
-- The task now waiting for a decision on a document.
SELECT t.id FROM approval_tasks t
JOIN workflow_instances i ON i.organization_id = t.organization_id AND i.id = t.workflow_instance_id
WHERE t.organization_id = @organization_id AND t.state = 'PENDING'
  AND (i.requisition_id = @document_id::uuid OR i.purchase_order_id = @document_id::uuid);

-- name: DecidedTask :one
-- Whether it was the last step, which stays true even if this is asked much later.
SELECT t.state, i.requisition_id, i.purchase_order_id,
  NOT EXISTS (SELECT 1 FROM workflow_steps later WHERE later.organization_id = s.organization_id
    AND later.workflow_version_id = s.workflow_version_id AND later.position > s.position) AS is_last
FROM approval_tasks t
JOIN workflow_steps s ON s.organization_id = t.organization_id AND s.id = t.workflow_step_id
JOIN workflow_instances i ON i.organization_id = t.organization_id AND i.id = t.workflow_instance_id
WHERE t.organization_id = @organization_id AND t.id = @id;

-- name: Notify :execrows
-- Tells every chosen member who may read the document, once per dedupe_key, and queues the
-- email. The choice is by user, by permission for the project, by approval task, or by a
-- combination of them.
WITH created AS (
  INSERT INTO notifications (id, organization_id, recipient_id, kind, subject_type, subject_id, title, dedupe_key)
  SELECT uuidv7(), m.organization_id, m.user_id, @kind::text, @subject_type::text, @subject_id::uuid, @title::text, @dedupe_key::text
  FROM memberships m
  WHERE m.organization_id = @organization_id
    AND (sqlc.narg(user_id)::uuid IS NULL OR m.user_id = sqlc.narg(user_id))
    AND (sqlc.narg(holding)::text IS NULL OR app.member_can(m.id, sqlc.narg(holding), @project_id::uuid, NULL))
    AND (sqlc.narg(task_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM approval_task_candidates c WHERE c.organization_id = m.organization_id
        AND c.approval_task_id = sqlc.narg(task_id) AND c.membership_id = m.id))
    AND m.user_id IS DISTINCT FROM sqlc.narg(actor_id)::uuid
    AND app.member_can(m.id, @read_permission::text, @project_id::uuid, sqlc.narg(owner_id)::uuid)
  ON CONFLICT (organization_id, dedupe_key, recipient_id) DO NOTHING
  RETURNING organization_id, id
)
INSERT INTO email_deliveries (notification_id, organization_id) SELECT id, organization_id FROM created;

-- name: ClaimEmail :one
-- Takes the oldest due email and hides it until the lease ends.
UPDATE email_deliveries SET lease_token = @lease_token::uuid, attempts = attempts + 1,
  available_at = now() + make_interval(secs => @lease_seconds::float8)
WHERE notification_id = (SELECT e.notification_id FROM email_deliveries e WHERE e.state = 'PENDING' AND e.available_at <= now()
                         ORDER BY e.available_at, e.notification_id LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING notification_id, organization_id, attempts;

-- name: EmailContent :one
-- No row if the recipient or the organization is no longer active.
SELECT n.title, n.subject_type, n.subject_id, u.email, u.display_name, o.name AS organization_name, o.slug
FROM notifications n
JOIN organizations o ON o.id = n.organization_id AND o.status = 'ACTIVE'
JOIN memberships m ON m.organization_id = n.organization_id AND m.user_id = n.recipient_id AND m.status = 'ACTIVE'
JOIN users u ON u.id = n.recipient_id
WHERE n.organization_id = @organization_id AND n.id = @id;

-- name: FinishEmail :execrows
UPDATE email_deliveries SET state = @state, finished_at = now(), lease_token = NULL, last_error = NULL
WHERE notification_id = @notification_id AND lease_token = @lease_token::uuid AND state = 'PENDING';

-- name: FailEmail :execrows
UPDATE email_deliveries SET state = @state, last_error = @last_error::text, lease_token = NULL,
  available_at = now() + make_interval(secs => @delay_seconds::float8)
WHERE notification_id = @notification_id AND lease_token = @lease_token::uuid AND state = 'PENDING';

-- name: OrganizationsAwake :many
-- Active organizations where the reminder hour of the day has come.
SELECT id FROM organizations
WHERE status = 'ACTIVE' AND extract(hour FROM @at::timestamptz AT TIME ZONE display_timezone) >= @from_hour::int
ORDER BY id;

-- name: ItemsToRemind :many
-- Late documents without a reminder for the current week of being late.
SELECT late.rule, late.subject_type, late.subject_id, late.item_id, late.requisition_number, late.order_number,
  late.project_id, late.requester_id, late.dedupe_key
FROM (
  SELECT o.*, concat('late:', o.rule, ':', o.item_id, ':', (o.days_late - 1) / 7)::text AS dedupe_key
  FROM overdue_items o WHERE o.organization_id = @organization_id
) late
WHERE NOT EXISTS (SELECT 1 FROM notifications n WHERE n.organization_id = @organization_id AND n.dedupe_key = late.dedupe_key)
ORDER BY late.due_date, late.subject_id;

-- name: ListNotifications :many
SELECT id, kind, title, subject_type, subject_id, read_at, created_at FROM notifications
WHERE organization_id = @organization_id AND recipient_id = @recipient_id
  AND (NOT @only_unread::boolean OR read_at IS NULL)
  AND (sqlc.narg(before_time)::timestamptz IS NULL OR (created_at, id) < (sqlc.narg(before_time), sqlc.narg(before_id)::uuid))
ORDER BY created_at DESC, id DESC LIMIT @row_limit;

-- name: CountUnread :one
SELECT count(*) FROM notifications WHERE organization_id = @organization_id AND recipient_id = @recipient_id AND read_at IS NULL;

-- name: MarkRead :one
UPDATE notifications SET read_at = COALESCE(read_at, now())
WHERE organization_id = @organization_id AND recipient_id = @recipient_id AND id = @id
RETURNING id, kind, title, subject_type, subject_id, read_at, created_at;

-- name: MarkAllRead :execrows
UPDATE notifications SET read_at = now()
WHERE organization_id = @organization_id AND recipient_id = @recipient_id AND read_at IS NULL;
