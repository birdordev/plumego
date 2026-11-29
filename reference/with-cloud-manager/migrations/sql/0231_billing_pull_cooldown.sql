CREATE TABLE cmp_billing_pull_cooldowns (
    tenant_id text NOT NULL,
    account_id text NOT NULL,
    retry_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, account_id),
    FOREIGN KEY (tenant_id, account_id) REFERENCES cmp_cloud_accounts ON DELETE CASCADE
);
