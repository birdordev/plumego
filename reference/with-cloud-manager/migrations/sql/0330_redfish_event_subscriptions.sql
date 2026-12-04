CREATE TABLE cmp_redfish_event_subscriptions (
    tenant_id text NOT NULL,
    account_id text NOT NULL,
    project_id text NOT NULL,
    remote_identity text NOT NULL,
    destination_sha256 text NOT NULL CHECK (destination_sha256 ~ '^[0-9a-f]{64}$'),
    status text NOT NULL CHECK (status IN ('creating','active','deleting','absent')),
    member_path text NOT NULL DEFAULT '',
    revision bigint NOT NULL CHECK (revision>0),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id,account_id),
    FOREIGN KEY (tenant_id,account_id) REFERENCES cmp_cloud_accounts,
    FOREIGN KEY (tenant_id,project_id) REFERENCES cmp_projects,
    CHECK ((status IN ('active','deleting')) = (member_path <> ''))
);
