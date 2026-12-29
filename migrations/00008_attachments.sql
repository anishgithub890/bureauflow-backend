-- Migration 8: files attached to documents, and the work queue that checks them.
-- +goose Up

CREATE TABLE attachments (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  requisition_id uuid,
  purchase_order_id uuid,
  goods_receipt_id uuid,
  invoice_id uuid,
  file_name text NOT NULL CHECK (length(file_name) BETWEEN 1 AND 200),
  object_key uuid NOT NULL UNIQUE,          -- random; the file name is never part of a storage path
  size_bytes bigint NOT NULL CHECK (size_bytes BETWEEN 1 AND 10485760),
  state text NOT NULL DEFAULT 'PENDING_UPLOAD' CHECK (state IN ('PENDING_UPLOAD','QUARANTINED','CLEAN','REJECTED')),
  upload_expires_at timestamptz NOT NULL,   -- until then the file in quarantine can still be replaced
  content_type text CHECK (content_type IN ('application/pdf','image/jpeg','image/png')),
  sha256 bytea CHECK (length(sha256) = 32), -- of the bytes that were scanned and released
  rejection_reason text CHECK (rejection_reason IN ('MISSING','WRONG_TYPE','TOO_LARGE','MALWARE','UNSCANNABLE')),
  uploaded_by uuid NOT NULL REFERENCES users(id),
  checked_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  FOREIGN KEY (organization_id, requisition_id) REFERENCES requisitions (organization_id, id),
  FOREIGN KEY (organization_id, purchase_order_id) REFERENCES purchase_orders (organization_id, id),
  FOREIGN KEY (organization_id, goods_receipt_id) REFERENCES goods_receipts (organization_id, id),
  FOREIGN KEY (organization_id, invoice_id) REFERENCES invoices (organization_id, id),
  CONSTRAINT attachment_one_subject CHECK (num_nonnulls(requisition_id, purchase_order_id, goods_receipt_id, invoice_id) = 1),
  CONSTRAINT attachment_clean_is_known CHECK ((state = 'CLEAN') = (sha256 IS NOT NULL AND content_type IS NOT NULL)),
  CONSTRAINT attachment_rejected_has_reason CHECK ((state = 'REJECTED') = (rejection_reason IS NOT NULL))
);
CREATE INDEX attachments_requisition_idx ON attachments (organization_id, requisition_id, created_at DESC, id DESC) WHERE requisition_id IS NOT NULL;
CREATE INDEX attachments_order_idx ON attachments (organization_id, purchase_order_id, created_at DESC, id DESC) WHERE purchase_order_id IS NOT NULL;
CREATE INDEX attachments_receipt_idx ON attachments (organization_id, goods_receipt_id, created_at DESC, id DESC) WHERE goods_receipt_id IS NOT NULL;
CREATE INDEX attachments_invoice_idx ON attachments (organization_id, invoice_id, created_at DESC, id DESC) WHERE invoice_id IS NOT NULL;

-- The next thing the worker must do with a file. What that is follows from the state of the
-- attachment: forget an upload that never came, check a file, or empty its quarantine.
CREATE TABLE attachment_jobs (
  attachment_id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  attempts smallint NOT NULL DEFAULT 0,
  available_at timestamptz NOT NULL, -- when it is due, or lease expiry while leased
  lease_token uuid,
  last_error text,
  FOREIGN KEY (organization_id, attachment_id) REFERENCES attachments (organization_id, id) ON DELETE CASCADE
);
CREATE INDEX attachment_jobs_claim_idx ON attachment_jobs (available_at, attachment_id);

-- ---------- row-level security and grants ----------
ALTER TABLE attachments ENABLE ROW LEVEL SECURITY;
ALTER TABLE attachments FORCE ROW LEVEL SECURITY;
ALTER TABLE attachment_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE attachment_jobs FORCE ROW LEVEL SECURITY;

-- The API can announce a file and say that it was uploaded. Only the worker can release or
-- reject one, only once, and only from quarantine.
CREATE POLICY tenant_read ON attachments FOR SELECT USING (organization_id = app.current_org_id());
CREATE POLICY announce ON attachments FOR INSERT TO bf_app
  WITH CHECK (organization_id = app.current_org_id() AND uploaded_by = app.current_user_id() AND state = 'PENDING_UPLOAD');
CREATE POLICY uploaded ON attachments FOR UPDATE TO bf_app
  USING (organization_id = app.current_org_id() AND uploaded_by = app.current_user_id() AND state = 'PENDING_UPLOAD')
  WITH CHECK (organization_id = app.current_org_id() AND state = 'QUARANTINED');
CREATE POLICY verdict ON attachments FOR UPDATE TO bf_worker
  USING (organization_id = app.current_org_id() AND state = 'QUARANTINED')
  WITH CHECK (organization_id = app.current_org_id() AND state IN ('CLEAN','REJECTED'));
CREATE POLICY forget ON attachments FOR DELETE TO bf_worker
  USING (organization_id = app.current_org_id() AND state = 'PENDING_UPLOAD');
CREATE POLICY tenant ON attachment_jobs TO bf_app
  USING (organization_id = app.current_org_id()) WITH CHECK (organization_id = app.current_org_id());
CREATE POLICY worker_claim ON attachment_jobs TO bf_worker USING (true) WITH CHECK (true);

GRANT SELECT ON attachments TO bf_app, bf_worker;
GRANT INSERT (id, organization_id, requisition_id, purchase_order_id, goods_receipt_id, invoice_id, file_name, object_key, size_bytes, upload_expires_at, uploaded_by) ON attachments TO bf_app;
GRANT UPDATE (state) ON attachments TO bf_app;
GRANT UPDATE (state, size_bytes, content_type, sha256, rejection_reason, checked_at) ON attachments TO bf_worker;
GRANT DELETE ON attachments TO bf_worker;
GRANT SELECT (attachment_id, organization_id) ON attachment_jobs TO bf_app;
GRANT INSERT (attachment_id, organization_id, available_at) ON attachment_jobs TO bf_app;
GRANT UPDATE (available_at) ON attachment_jobs TO bf_app;
GRANT SELECT, DELETE ON attachment_jobs TO bf_worker;
GRANT UPDATE (attempts, available_at, lease_token, last_error) ON attachment_jobs TO bf_worker;

-- +goose Down
DROP TABLE attachment_jobs, attachments;
