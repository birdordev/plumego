SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_project_alert_delivery_retries (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    sink_id text NOT NULL,
    event_id uuid NOT NULL,
    failed_at timestamptz NOT NULL,
    requeued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    alert_id uuid NOT NULL,
    topic text NOT NULL CHECK (topic IN ('project.alert.opened','project.alert.resolved')),
    channel text NOT NULL CHECK (channel IN ('webhook','smtp')),
    rule text NOT NULL,
    attempts integer NOT NULL CHECK (attempts>=0),
    reason text NOT NULL,
    http_status integer CHECK (http_status BETWEEN 100 AND 599),
    actor_id text NOT NULL,
    PRIMARY KEY (tenant_id,project_id,sink_id,event_id,failed_at),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects ON DELETE CASCADE
);

CREATE INDEX cmp_project_alert_retries_recent
    ON cmp_project_alert_delivery_retries (tenant_id,project_id,requeued_at DESC,sink_id DESC,event_id DESC,failed_at DESC);
