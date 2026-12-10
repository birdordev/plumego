SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_host_samples (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    resource_id text NOT NULL,
    minute timestamptz NOT NULL,
    measured_at timestamptz NOT NULL,
    cpu_milli bigint NOT NULL CHECK (cpu_milli >= 0),
    memory_bytes bigint NOT NULL CHECK (memory_bytes >= 0),
    PRIMARY KEY (tenant_id, project_id, connector_id, minute),
    FOREIGN KEY (tenant_id, project_id, connector_id)
        REFERENCES cmp_local_connectors (tenant_id, project_id, connector_id)
);
