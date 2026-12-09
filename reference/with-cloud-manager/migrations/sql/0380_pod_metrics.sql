SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_pod_monitor_scopes
    ADD COLUMN metrics_at timestamptz,
    ADD COLUMN metrics_pending_at timestamptz;

CREATE TABLE cmp_pod_monitor_usage (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    cluster_id text NOT NULL,
    namespace text NOT NULL,
    report_at timestamptz NOT NULL,
    pod_uid text NOT NULL,
    container text NOT NULL,
    sampled_at timestamptz NOT NULL,
    window_ms bigint NOT NULL,
    cpu_milli bigint NOT NULL,
    memory_bytes bigint NOT NULL,
    PRIMARY KEY (tenant_id, project_id, cluster_id, namespace, report_at, pod_uid, container),
    FOREIGN KEY (tenant_id, project_id, cluster_id, namespace)
        REFERENCES cmp_pod_monitor_scopes(tenant_id, project_id, cluster_id, namespace) ON DELETE CASCADE
);

CREATE TABLE cmp_pod_monitor_rollups (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    cluster_id text NOT NULL,
    namespace text NOT NULL,
    bucket timestamptz NOT NULL,
    measured integer NOT NULL,
    cpu_milli bigint,
    memory_bytes bigint,
    PRIMARY KEY (tenant_id, project_id, cluster_id, namespace, bucket),
    FOREIGN KEY (tenant_id, project_id, cluster_id, namespace)
        REFERENCES cmp_pod_monitor_scopes(tenant_id, project_id, cluster_id, namespace) ON DELETE CASCADE
);
