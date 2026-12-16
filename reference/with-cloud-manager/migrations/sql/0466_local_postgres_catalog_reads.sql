SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_postgres_catalog_reads (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    id text NOT NULL,
    instance text NOT NULL,
    generation text NOT NULL CHECK (generation ~ '^[0-9a-f]{64}$'),
    needle text NOT NULL CHECK (octet_length(needle)<=256),
    after_name text NOT NULL CHECK (octet_length(after_name)<=256),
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
    CHECK ((status='ready')=(result IS NOT NULL)),
    CHECK (result IS NULL OR jsonb_typeof(result)='object')
);

CREATE INDEX cmp_local_postgres_catalog_expiry
    ON cmp_local_postgres_catalog_reads(tenant_id,project_id,expires_at);
