SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_container_monitor_sources (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    engine text NOT NULL,
    identity_digest text NOT NULL,
    colima text NOT NULL,
    last_attempt timestamptz NOT NULL,
    observed_at timestamptz,
    unavailable boolean NOT NULL,
    log_available boolean NOT NULL,
    report_digest bytea NOT NULL,
    containers jsonb NOT NULL DEFAULT '[]',
    PRIMARY KEY (tenant_id,project_id,connector_id,engine),
    FOREIGN KEY (tenant_id,project_id,connector_id) REFERENCES cmp_local_connectors ON DELETE CASCADE
);

CREATE TABLE cmp_container_monitor_samples (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    engine text NOT NULL,
    bucket timestamptz NOT NULL,
    container_id text NOT NULL,
    compose_project text NOT NULL,
    at timestamptz NOT NULL,
    cpu_milli bigint,
    memory_bytes bigint,
    rx_bytes bigint,
    tx_bytes bigint,
    PRIMARY KEY (tenant_id,project_id,connector_id,engine,bucket,container_id),
    FOREIGN KEY (tenant_id,project_id,connector_id,engine) REFERENCES cmp_container_monitor_sources ON DELETE CASCADE
);
CREATE INDEX cmp_container_monitor_sample_id ON cmp_container_monitor_samples
    (tenant_id,project_id,connector_id,engine,container_id,bucket);

CREATE TABLE cmp_container_monitor_events (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    engine text NOT NULL,
    at timestamptz NOT NULL,
    container_id text NOT NULL,
    code text NOT NULL CHECK (code IN ('discovered','removed','state_changed','health_changed','restarted','oom_killed')),
    PRIMARY KEY (tenant_id,project_id,connector_id,engine,at,container_id,code),
    FOREIGN KEY (tenant_id,project_id,connector_id,engine) REFERENCES cmp_container_monitor_sources ON DELETE CASCADE
);
CREATE INDEX cmp_container_monitor_event_id ON cmp_container_monitor_events
    (tenant_id,project_id,connector_id,engine,container_id,at DESC);
