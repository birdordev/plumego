SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_catalogs
    ADD COLUMN write_keys jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(write_keys)='object');

CREATE TABLE cmp_local_workspace_edit_payloads (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    operation_id text NOT NULL,
    site_key text NOT NULL,
    sealed jsonb NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, project_id, connector_id, operation_id),
    FOREIGN KEY (tenant_id, project_id, connector_id, operation_id)
        REFERENCES cmp_local_operations(tenant_id, project_id, connector_id, operation_id)
);

CREATE INDEX cmp_local_workspace_edit_payloads_expiry
    ON cmp_local_workspace_edit_payloads (tenant_id, project_id, expires_at);
