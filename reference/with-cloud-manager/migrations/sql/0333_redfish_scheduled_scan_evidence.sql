SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_redfish_scheduled_scan_evidence (
    scope_id bigint PRIMARY KEY REFERENCES cmp_inventory_scopes ON DELETE CASCADE,
    schedule_id bigint NOT NULL CHECK (schedule_id>0),
    schedule_fence bigint NOT NULL CHECK (schedule_fence>0),
    generation bigint NOT NULL CHECK (generation>0),
    credential_revision bigint NOT NULL CHECK (credential_revision>0),
    started_at timestamptz NOT NULL,
    completed_at timestamptz NOT NULL CHECK (completed_at>=started_at)
);
