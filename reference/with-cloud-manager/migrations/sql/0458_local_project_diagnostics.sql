SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_project_logs (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    id text NOT NULL,
    name text NOT NULL,
    version text NOT NULL,
    revision text NOT NULL,
    requester text NOT NULL,
    membership_revision bigint NOT NULL,
    status text NOT NULL CHECK (status IN ('pending','claimed','ready','unavailable')),
    expires_at timestamptz NOT NULL,
    lease text,
    lease_until timestamptz,
    result jsonb,
    PRIMARY KEY (tenant_id,project_id,connector_id,id),
    FOREIGN KEY (tenant_id,project_id,connector_id) REFERENCES cmp_local_connectors ON DELETE CASCADE,
    FOREIGN KEY (tenant_id,requester) REFERENCES cmp_principals (tenant_id,principal_id),
    CHECK (result IS NULL OR jsonb_typeof(result)='array')
);

CREATE INDEX cmp_local_project_logs_expiry ON cmp_local_project_logs(tenant_id, project_id, expires_at);
