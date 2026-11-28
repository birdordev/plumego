CREATE TABLE cmp_tenant_administrators (
    tenant_id text NOT NULL,
    principal_id text NOT NULL,
    active boolean NOT NULL,
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    PRIMARY KEY (tenant_id,principal_id),
    FOREIGN KEY (tenant_id,principal_id) REFERENCES cmp_principals
);

CREATE TABLE cmp_tenant_administration_events (
    event_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tenant_id text NOT NULL REFERENCES cmp_tenants,
    action text NOT NULL CHECK (action IN ('set-tenant-administrator','create-project')),
    subject_id text NOT NULL,
    principal_id text NOT NULL,
    actor_id text,
    database_role text NOT NULL DEFAULT current_user,
    revision bigint NOT NULL CHECK (revision > 0),
    active boolean,
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (action <> 'create-project' OR (actor_id IS NOT NULL AND active IS NULL)),
    CHECK (action <> 'set-tenant-administrator' OR (actor_id IS NULL AND active IS NOT NULL)),
    FOREIGN KEY (tenant_id,principal_id) REFERENCES cmp_principals,
    FOREIGN KEY (tenant_id,actor_id) REFERENCES cmp_principals,
    UNIQUE (tenant_id,action,subject_id,revision)
);

CREATE INDEX cmp_tenant_administration_events_page
    ON cmp_tenant_administration_events (tenant_id,event_id);
