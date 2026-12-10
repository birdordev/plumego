SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_workspace_catalogs (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    sources jsonb NOT NULL CHECK (jsonb_typeof(sources)='object'),
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, project_id, connector_id),
    FOREIGN KEY (tenant_id, project_id, connector_id)
        REFERENCES cmp_local_connectors(tenant_id, project_id, connector_id)
);

CREATE TABLE cmp_local_workspace_reads (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    id text NOT NULL,
    requester text NOT NULL,
    requester_revision bigint NOT NULL CHECK (requester_revision > 0),
    input jsonb NOT NULL,
    status text NOT NULL CHECK (status IN ('pending','claimed','ready','unavailable')),
    lease_hash bytea,
    lease_until timestamptz,
    expires_at timestamptz NOT NULL,
    sealed jsonb,
    PRIMARY KEY (tenant_id, project_id, connector_id, id),
    FOREIGN KEY (tenant_id, project_id, connector_id)
        REFERENCES cmp_local_connectors(tenant_id, project_id, connector_id),
    FOREIGN KEY (tenant_id, requester) REFERENCES cmp_principals(tenant_id, principal_id),
    CHECK ((lease_hash IS NULL) = (lease_until IS NULL)),
    CHECK ((status='pending') = (lease_hash IS NULL)),
    CHECK ((status='ready') = (sealed IS NOT NULL))
);

CREATE INDEX cmp_local_workspace_reads_expires
    ON cmp_local_workspace_reads(tenant_id,project_id,expires_at);
