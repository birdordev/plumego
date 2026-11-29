CREATE TABLE cmp_cmdb_consumer_rebases (
    source_url text NOT NULL,
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    fingerprint text NOT NULL CHECK (fingerprint ~ '^cmdb-consumer-rebase-v1:[0-9a-f]{64}$'),
    evidence jsonb NOT NULL,
    applied_at timestamptz NOT NULL,
    PRIMARY KEY (source_url,tenant_id,project_id,fingerprint),
    FOREIGN KEY (source_url,tenant_id,project_id) REFERENCES cmp_cmdb_consumer_checkpoints
);
