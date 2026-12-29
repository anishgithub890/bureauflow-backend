-- +goose Up
-- Identity, tenancy, projects and audit. Design: docs/architecture/DATABASE_DESIGN.md

CREATE TABLE users (
  id uuid PRIMARY KEY,
  issuer text NOT NULL,
  subject text NOT NULL,
  email text NOT NULL,
  email_verified boolean NOT NULL DEFAULT false,
  display_name text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (issuer, subject)
);

CREATE TABLE organizations (
  id uuid PRIMARY KEY,
  name text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 200),
  slug text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9](-?[a-z0-9])+$' AND length(slug) BETWEEN 3 AND 63),
  status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','SUSPENDED')),
  display_timezone text NOT NULL DEFAULT 'Asia/Dubai',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE memberships (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  user_id uuid NOT NULL REFERENCES users(id),
  status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','REVOKED')),
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, user_id)
);
CREATE INDEX memberships_user_idx ON memberships (user_id);
CREATE INDEX memberships_list_idx ON memberships (organization_id, created_at DESC, id DESC);

CREATE TABLE permissions (key text PRIMARY KEY CHECK (key ~ '^[a-z_]+\.[a-z_]+$'));
INSERT INTO permissions (key) VALUES
  ('member.manage'),
  ('workflow.manage'),
  ('project.manage'),
  ('project.read'),
  ('budget.read'),
  ('budget.adjust'),
  ('budget.create'),
  ('budget.approve'),
  ('requisition.create'),
  ('requisition.submit'),
  ('requisition.cancel'),
  ('requisition.read'),
  ('approval.decide'),
  ('supplier.manage'),
  ('quotation.manage'),
  ('po.manage'),
  ('po.issue'),
  ('po.read'),
  ('receipt.post'),
  ('invoice.enter'),
  ('invoice.read'),
  ('invoice.authorize'),
  ('payment.record'),
  ('audit.read');

CREATE TABLE roles (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  key text NOT NULL,
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, key)
);

CREATE TABLE role_permissions (
  organization_id uuid NOT NULL,
  role_id uuid NOT NULL,
  permission_key text NOT NULL REFERENCES permissions(key),
  scope text NOT NULL CHECK (scope IN ('ORG','PROJECT','OWN')),
  PRIMARY KEY (organization_id, role_id, permission_key),
  FOREIGN KEY (organization_id, role_id) REFERENCES roles (organization_id, id)
);

CREATE TABLE member_roles (
  organization_id uuid NOT NULL,
  membership_id uuid NOT NULL,
  role_id uuid NOT NULL,
  granted_by uuid NOT NULL REFERENCES users(id),
  granted_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (organization_id, membership_id, role_id),
  FOREIGN KEY (organization_id, membership_id) REFERENCES memberships (organization_id, id),
  FOREIGN KEY (organization_id, role_id) REFERENCES roles (organization_id, id)
);

CREATE TABLE invitations (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  email text NOT NULL CHECK (email = lower(btrim(email))),
  token_hash bytea NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
  expires_at timestamptz NOT NULL,
  accepted_at timestamptz,
  revoked_at timestamptz,
  invited_by uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  CHECK (accepted_at IS NULL OR revoked_at IS NULL)
);
CREATE UNIQUE INDEX invitations_one_open_idx ON invitations (organization_id, email)
  WHERE accepted_at IS NULL AND revoked_at IS NULL;

CREATE TABLE invitation_roles (
  organization_id uuid NOT NULL,
  invitation_id uuid NOT NULL,
  role_id uuid NOT NULL,
  PRIMARY KEY (organization_id, invitation_id, role_id),
  FOREIGN KEY (organization_id, invitation_id) REFERENCES invitations (organization_id, id),
  FOREIGN KEY (organization_id, role_id) REFERENCES roles (organization_id, id)
);

CREATE TABLE projects (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  code text NOT NULL CHECK (code ~ '^[A-Z0-9][A-Z0-9-]{0,29}$'),
  name text NOT NULL,
  status text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','ARCHIVED')),
  version integer NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, code)
);
CREATE INDEX projects_list_idx ON projects (organization_id, created_at DESC, id DESC);

CREATE TABLE sites (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL,
  project_id uuid NOT NULL,
  name text NOT NULL,
  address text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (organization_id, project_id, id),
  UNIQUE (organization_id, project_id, name),
  FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id)
);

CREATE TABLE project_members (
  organization_id uuid NOT NULL,
  project_id uuid NOT NULL,
  membership_id uuid NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (organization_id, project_id, membership_id),
  FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id),
  FOREIGN KEY (organization_id, membership_id) REFERENCES memberships (organization_id, id)
);
CREATE INDEX project_members_member_idx ON project_members (organization_id, membership_id);

CREATE TABLE cost_categories (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  name text NOT NULL,
  is_active boolean NOT NULL DEFAULT true,
  UNIQUE (organization_id, id),
  UNIQUE (organization_id, name)
);

CREATE TABLE audit_logs (
  id uuid PRIMARY KEY,
  organization_id uuid NOT NULL REFERENCES organizations(id),
  actor_id uuid REFERENCES users(id),             -- NULL = system (worker)
  action text NOT NULL,
  entity_type text NOT NULL,
  entity_id uuid NOT NULL,
  correlation_id text NOT NULL,
  before jsonb,
  after jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_logs_entity_idx ON audit_logs (organization_id, entity_id, created_at DESC, id DESC);
CREATE INDEX audit_logs_time_idx ON audit_logs (organization_id, created_at DESC, id DESC);

-- Lookups needed before a tenant is known. They run as bf_definer, which bypasses RLS.
-- +goose StatementBegin
CREATE FUNCTION app.sync_user(p_id uuid, p_issuer text, p_subject text, p_email text,
                              p_verified boolean, p_name text) RETURNS uuid
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
DECLARE result uuid;
BEGIN
  -- Usual case: nothing changed since the last request, so nothing is written.
  SELECT id INTO result FROM users
  WHERE issuer = p_issuer AND subject = p_subject AND email = lower(btrim(p_email))
    AND email_verified = p_verified AND display_name = p_name;
  IF FOUND THEN RETURN result; END IF;

  INSERT INTO users (id, issuer, subject, email, email_verified, display_name)
  VALUES (p_id, p_issuer, p_subject, lower(btrim(p_email)), p_verified, p_name)
  ON CONFLICT (issuer, subject) DO UPDATE SET
    email = excluded.email, email_verified = excluded.email_verified,
    display_name = excluded.display_name, updated_at = now()
  RETURNING id INTO result;
  RETURN result;
END $$;
-- +goose StatementEnd

-- Returns only the tenant; every other invitation check runs under RLS in that tenant.
-- +goose StatementBegin
CREATE FUNCTION app.invitation_org(p_token_hash bytea) RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp AS $$
  SELECT organization_id FROM invitations WHERE token_hash = p_token_hash
$$;
-- +goose StatementEnd

GRANT SELECT, INSERT, UPDATE ON users TO bf_definer;
GRANT SELECT ON invitations TO bf_definer;
REVOKE EXECUTE ON FUNCTION app.sync_user(uuid, text, text, text, boolean, text), app.invitation_org(bytea) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app.sync_user(uuid, text, text, text, boolean, text), app.invitation_org(bytea) TO bf_app;
ALTER FUNCTION app.sync_user(uuid, text, text, text, boolean, text) OWNER TO bf_definer;
ALTER FUNCTION app.invitation_org(bytea) OWNER TO bf_definer;

-- Tenant isolation. FORCE applies it to the table owner too.
-- +goose StatementBegin
DO $$ DECLARE t text; BEGIN
  FOREACH t IN ARRAY ARRAY['memberships', 'roles', 'role_permissions', 'member_roles', 'invitations', 'invitation_roles', 'projects', 'sites', 'project_members', 'cost_categories', 'audit_logs'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant ON %I TO bf_app, bf_worker
      USING (organization_id = app.current_org_id())
      WITH CHECK (organization_id = app.current_org_id())', t);
  END LOOP;
END $$;
-- +goose StatementEnd
ALTER TABLE organizations ENABLE ROW LEVEL SECURITY;
ALTER TABLE organizations FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant ON organizations TO bf_app, bf_worker
  USING (id = app.current_org_id()) WITH CHECK (id = app.current_org_id());
ALTER TABLE users ENABLE ROW LEVEL SECURITY;
ALTER TABLE users FORCE ROW LEVEL SECURITY;
CREATE POLICY visible ON users FOR SELECT TO bf_app, bf_worker USING (
  id = app.current_user_id()
  OR EXISTS (SELECT 1 FROM memberships m
             WHERE m.user_id = users.id AND m.organization_id = app.current_org_id()));

-- GET /me lists a user's own tenants. Active only while NO tenant is selected.
CREATE POLICY own_memberships ON memberships FOR SELECT TO bf_app
  USING (app.current_org_id() IS NULL AND user_id = app.current_user_id());
CREATE POLICY own_organizations ON organizations FOR SELECT TO bf_app
  USING (app.current_org_id() IS NULL AND EXISTS (
    SELECT 1 FROM memberships m WHERE m.organization_id = organizations.id
      AND m.user_id = app.current_user_id() AND m.status = 'ACTIVE'));
CREATE POLICY worker_tenants ON organizations FOR SELECT TO bf_worker USING (true);

-- Grants. Anything not listed is denied.
GRANT SELECT ON users, organizations, memberships, permissions, roles, role_permissions, member_roles, invitations, invitation_roles, projects, sites, project_members, cost_categories, audit_logs TO bf_app;
GRANT SELECT ON users, organizations, memberships, permissions, roles, role_permissions, member_roles, projects, sites, project_members, cost_categories, audit_logs TO bf_worker;
GRANT INSERT ON organizations, memberships, roles, role_permissions, member_roles, invitations, invitation_roles, projects, sites, project_members, cost_categories, audit_logs TO bf_app;
GRANT INSERT ON audit_logs TO bf_worker;
GRANT UPDATE (name, display_timezone, updated_at) ON organizations TO bf_app;
GRANT UPDATE (status, updated_at) ON memberships TO bf_app;
GRANT UPDATE (accepted_at, revoked_at) ON invitations TO bf_app;
GRANT UPDATE (name, status, version, updated_at) ON projects TO bf_app;
GRANT UPDATE (name, address, updated_at) ON sites TO bf_app;
GRANT UPDATE (name, is_active) ON cost_categories TO bf_app;
GRANT DELETE ON member_roles, project_members TO bf_app;

-- +goose Down
DROP FUNCTION app.invitation_org(bytea);
DROP FUNCTION app.sync_user(uuid, text, text, text, boolean, text);
DROP TABLE audit_logs, cost_categories, project_members, sites, projects, invitation_roles, invitations, member_roles, role_permissions, roles, permissions, memberships, organizations, users;
