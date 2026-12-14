SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_local_workspace_upload_quotas (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    revision bigint NOT NULL CHECK (revision BETWEEN 1 AND 9007199254740991),
    session_limit integer NOT NULL CHECK (session_limit BETWEEN 0 AND 4),
    byte_limit bigint NOT NULL CHECK (byte_limit BETWEEN 0 AND 268435456),
    PRIMARY KEY (tenant_id, project_id),
    FOREIGN KEY (tenant_id, project_id) REFERENCES cmp_projects (tenant_id, project_id) ON DELETE CASCADE
);
