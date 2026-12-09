SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_container_monitor_sources ADD COLUMN unhealthy_since jsonb NOT NULL DEFAULT '{}';

CREATE TABLE cmp_container_monitor_logs (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    engine text NOT NULL,
    id text NOT NULL,
    container_id text NOT NULL,
    started_at timestamptz NOT NULL,
    requester text NOT NULL,
    lines integer NOT NULL CHECK (lines BETWEEN 1 AND 100),
    status text NOT NULL CHECK (status IN ('pending','claimed','ready','unavailable')),
    expires_at timestamptz NOT NULL,
    lease text,
    lease_until timestamptz,
    result jsonb,
    PRIMARY KEY (tenant_id,project_id,connector_id,engine,id),
    FOREIGN KEY (tenant_id,project_id,connector_id,engine) REFERENCES cmp_container_monitor_sources ON DELETE CASCADE,
    FOREIGN KEY (tenant_id,requester) REFERENCES cmp_principals (tenant_id,principal_id)
);
