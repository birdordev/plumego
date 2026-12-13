SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_audit ADD COLUMN local_connector_id text;

CREATE INDEX cmp_project_audit_local_connector_recent ON cmp_project_audit
    (tenant_id,project_id,local_connector_id,occurred_at DESC,audit_id DESC)
    WHERE local_connector_id IS NOT NULL;

CREATE TABLE cmp_local_diagnostic_events (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    at timestamptz NOT NULL,
    source text NOT NULL CHECK (source IN ('connector','host','fleet')),
    subject text NOT NULL,
    context text NOT NULL,
    code text NOT NULL,
    state text NOT NULL,
    PRIMARY KEY (tenant_id,project_id,connector_id,at,source,subject,context,code),
    FOREIGN KEY (tenant_id,project_id,connector_id) REFERENCES cmp_local_connectors ON DELETE CASCADE
);

CREATE INDEX cmp_local_diagnostic_events_expiry ON cmp_local_diagnostic_events (tenant_id,project_id,at);

CREATE INDEX cmp_project_alert_acknowledged_at ON cmp_project_alerts (tenant_id,project_id,acknowledged_at)
    WHERE acknowledged_at IS NOT NULL;
CREATE INDEX cmp_project_alert_resolved_at ON cmp_project_alerts (tenant_id,project_id,resolved_at)
    WHERE resolved_at IS NOT NULL;
