SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_pod_monitor_scopes (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    cluster_id text NOT NULL,
    namespace text NOT NULL,
    site text NOT NULL,
    connector_id text NOT NULL,
    generation bigint NOT NULL DEFAULT 0,
    published bigint,
    observed_at timestamptz,
    resource_version text,
    pending_version text,
    report_id text,
    next_part integer NOT NULL DEFAULT 0,
    last_part bytea,
    item_count integer NOT NULL DEFAULT 0 CHECK (item_count BETWEEN 0 AND 10000),
    PRIMARY KEY (tenant_id, project_id, cluster_id, namespace),
    FOREIGN KEY (tenant_id, project_id, connector_id)
        REFERENCES cmp_local_connectors (tenant_id, project_id, connector_id),
    CHECK ((published IS NULL) = (observed_at IS NULL))
);

CREATE TABLE cmp_pod_monitor_pods (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    cluster_id text NOT NULL,
    namespace text NOT NULL,
    generation bigint NOT NULL,
    uid text NOT NULL,
    name text NOT NULL,
    node text NOT NULL,
    state text NOT NULL,
    document jsonb NOT NULL,
    PRIMARY KEY (tenant_id, project_id, cluster_id, namespace, generation, uid),
    UNIQUE (tenant_id, project_id, cluster_id, namespace, generation, name),
    FOREIGN KEY (tenant_id, project_id, cluster_id, namespace)
        REFERENCES cmp_pod_monitor_scopes (tenant_id, project_id, cluster_id, namespace) ON DELETE CASCADE
);

CREATE INDEX cmp_pod_monitor_state ON cmp_pod_monitor_pods
    (tenant_id, project_id, cluster_id, namespace, generation, state, uid);

CREATE INDEX cmp_pod_monitor_node ON cmp_pod_monitor_pods
    (tenant_id, project_id, cluster_id, namespace, generation, node, uid);
