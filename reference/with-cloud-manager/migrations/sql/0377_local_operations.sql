SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_operations (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    operation_id text NOT NULL,
    plan jsonb NOT NULL,
    requester text NOT NULL,
    approver text,
    status text NOT NULL CHECK (status IN ('requested','approved','claimed','succeeded','rejected','uncertain','cancelled')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    approved_until timestamptz,
    claim_until timestamptz,
    receipt jsonb,
    PRIMARY KEY (tenant_id, project_id, connector_id, operation_id),
    FOREIGN KEY (tenant_id, project_id, connector_id)
        REFERENCES cmp_local_connectors (tenant_id, project_id, connector_id),
    CHECK (approver IS NULL OR approver <> requester)
);

CREATE INDEX cmp_local_operations_dispatch
    ON cmp_local_operations (tenant_id, project_id, connector_id, status, created_at, operation_id)
    WHERE status IN ('approved','claimed','uncertain');

CREATE UNIQUE INDEX cmp_local_operations_single_execution
    ON cmp_local_operations (tenant_id, project_id, connector_id)
    WHERE status IN ('claimed','uncertain');
