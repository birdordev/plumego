SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_native_lnmp_reclaim_status (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    operation_id text NOT NULL,
    state text NOT NULL CHECK (state IN ('scheduled','reclaiming','reclaimed','cancelled')),
    not_before timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id,project_id,connector_id,operation_id),
    FOREIGN KEY (tenant_id,project_id,connector_id,operation_id) REFERENCES cmp_local_operations ON DELETE CASCADE
);

CREATE INDEX cmp_local_native_lnmp_reclaim_operations
    ON cmp_local_operations (tenant_id,project_id,connector_id,operation_id)
    WHERE status='succeeded' AND plan->>'kind'='site-gateway' AND plan->>'action'='retire' AND receipt->>'state'='retired';
