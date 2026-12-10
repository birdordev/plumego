SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_local_workspace_catalogs
    ADD COLUMN upload_sources jsonb NOT NULL DEFAULT '{}'::jsonb
    CHECK (jsonb_typeof(upload_sources)='object');

CREATE TABLE cmp_local_workspace_uploads (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    upload_id text NOT NULL,
    requester text NOT NULL,
    requester_revision bigint NOT NULL CHECK (requester_revision > 0),
    manifest jsonb NOT NULL,
    site_key text NOT NULL,
    next_offset bigint NOT NULL DEFAULT 0 CHECK (next_offset BETWEEN 0 AND 16777216),
    submitted boolean NOT NULL DEFAULT false,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, project_id, connector_id, upload_id),
    FOREIGN KEY (tenant_id, project_id, connector_id)
        REFERENCES cmp_local_connectors(tenant_id, project_id, connector_id),
    FOREIGN KEY (tenant_id, requester) REFERENCES cmp_principals(tenant_id, principal_id)
);

CREATE INDEX cmp_local_workspace_uploads_expires ON cmp_local_workspace_uploads(tenant_id, project_id, expires_at);

CREATE TABLE cmp_local_workspace_upload_parts (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    upload_id text NOT NULL,
    byte_offset bigint NOT NULL CHECK (byte_offset BETWEEN 0 AND 16777215 AND byte_offset % 131072 = 0),
    sealed jsonb NOT NULL,
    PRIMARY KEY (tenant_id, project_id, connector_id, upload_id, byte_offset),
    FOREIGN KEY (tenant_id, project_id, connector_id, upload_id)
        REFERENCES cmp_local_workspace_uploads ON DELETE CASCADE
);
