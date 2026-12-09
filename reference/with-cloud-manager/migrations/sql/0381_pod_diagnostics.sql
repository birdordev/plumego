SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_pod_monitor_scopes ADD COLUMN logs_at timestamptz;

CREATE TABLE cmp_pod_monitor_events (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    cluster_id text NOT NULL,
    namespace text NOT NULL,
    event_uid text NOT NULL,
    pod_uid text NOT NULL,
    seen_at timestamptz NOT NULL,
    body jsonb NOT NULL,
    PRIMARY KEY (tenant_id,project_id,cluster_id,namespace,event_uid),
    FOREIGN KEY (tenant_id,project_id,cluster_id,namespace)
        REFERENCES cmp_pod_monitor_scopes(tenant_id,project_id,cluster_id,namespace) ON DELETE CASCADE
);
CREATE INDEX cmp_pod_monitor_events_timeline ON cmp_pod_monitor_events
    (tenant_id,project_id,cluster_id,namespace,pod_uid,seen_at DESC,event_uid);
CREATE INDEX cmp_pod_monitor_recent_events ON cmp_pod_monitor_events
    (tenant_id,project_id,cluster_id,namespace,seen_at DESC,event_uid);

CREATE TABLE cmp_pod_monitor_log_requests (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    cluster_id text NOT NULL,
    namespace text NOT NULL,
    id text NOT NULL,
    pod_uid text NOT NULL,
    pod_name text NOT NULL,
    container text NOT NULL,
    previous boolean NOT NULL,
    lines integer NOT NULL CHECK(lines BETWEEN 1 AND 500),
    requester text NOT NULL,
    expires_at timestamptz NOT NULL,
    status text NOT NULL CHECK (status IN ('pending','claimed','ready','unavailable')),
    result jsonb,
    PRIMARY KEY (tenant_id,project_id,cluster_id,namespace,id),
    FOREIGN KEY (tenant_id,project_id,cluster_id,namespace)
        REFERENCES cmp_pod_monitor_scopes(tenant_id,project_id,cluster_id,namespace) ON DELETE CASCADE
);
CREATE INDEX cmp_pod_monitor_log_queue ON cmp_pod_monitor_log_requests
    (tenant_id,project_id,cluster_id,namespace,status,expires_at);
