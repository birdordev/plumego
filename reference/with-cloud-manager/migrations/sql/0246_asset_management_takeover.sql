CREATE TABLE cmp_asset_management_takeovers (
    request_id text PRIMARY KEY,
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    requester_id text NOT NULL,
    requester_revision bigint NOT NULL CHECK (requester_revision>0),
    credential_revision bigint NOT NULL CHECK (credential_revision>0),
    ownership_revision bigint NOT NULL CHECK (ownership_revision>0),
    mode_revision bigint NOT NULL CHECK (mode_revision>0),
    mode text NOT NULL CHECK (mode IN ('observe','platform','external')),
    coverage text NOT NULL CHECK (coverage IN ('','power','lifecycle')),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','rejected')),
    reviewer_id text,
    reviewed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    expires_at timestamptz NOT NULL DEFAULT statement_timestamp()+interval '24 hours',
    CHECK (expires_at>created_at),
    CHECK ((status='pending' AND reviewer_id IS NULL AND reviewed_at IS NULL) OR
        (status<>'pending' AND reviewer_id IS NOT NULL AND reviewer_id<>requester_id AND reviewed_at IS NOT NULL)),
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    FOREIGN KEY (tenant_id,requester_id) REFERENCES cmp_principals,
    FOREIGN KEY (tenant_id,reviewer_id) REFERENCES cmp_principals,
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects
);

CREATE INDEX cmp_asset_management_takeover_pending ON cmp_asset_management_takeovers
    (tenant_id,project_id,scope_id,external_id,created_at DESC) WHERE status='pending';
