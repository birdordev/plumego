CREATE TABLE cmp_kubernetes_job_failure_observations (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    schedule_id bigint NOT NULL REFERENCES cmp_inventory_schedules ON DELETE CASCADE,
    enabled_at timestamptz NOT NULL,
    project_id text NOT NULL,
    credential_revision bigint NOT NULL CHECK (credential_revision>0),
    job_uid text NOT NULL CHECK (job_uid ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$'),
    finished_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at>finished_at),
    failure_code text NOT NULL CHECK (failure_code IN ('backoff_limit_exceeded','deadline_exceeded','pod_failure_policy','failed')),
    PRIMARY KEY (scope_id,external_id,schedule_id,enabled_at,project_id,credential_revision,job_uid),
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects ON DELETE CASCADE
);

CREATE INDEX cmp_kubernetes_job_failure_expiration ON cmp_kubernetes_job_failure_observations (expires_at);
