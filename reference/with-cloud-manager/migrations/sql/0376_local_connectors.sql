SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_connectors (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    agent_id text NOT NULL,
    revoked_at timestamptz,
    last_seen_at timestamptz,
    observed_at timestamptz,
    sequence bigint NOT NULL DEFAULT 0 CHECK (sequence >= 0),
    report_digest bytea,
    resources jsonb,
    PRIMARY KEY (tenant_id, project_id, connector_id),
    UNIQUE (tenant_id, project_id, agent_id),
    FOREIGN KEY (tenant_id, project_id, agent_id)
        REFERENCES cmp_project_service_accounts (tenant_id, project_id, principal_id),
    CHECK ((resources IS NULL) = (observed_at IS NULL)),
    CHECK ((sequence = 0) = (report_digest IS NULL)),
    CHECK ((sequence = 0) = (last_seen_at IS NULL))
);
