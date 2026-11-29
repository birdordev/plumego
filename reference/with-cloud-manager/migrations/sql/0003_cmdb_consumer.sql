CREATE TABLE cmp_cmdb_consumer_checkpoints (
    source_url text NOT NULL,
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    generation bigint NOT NULL DEFAULT 0 CHECK (generation >= 0),
    asset_count integer NOT NULL DEFAULT 0 CHECK (asset_count >= 0),
    source_digest text CHECK (source_digest ~ '^[0-9a-f]{64}$'),
    captured_at timestamptz,
    applied_at timestamptz,
    mode text CHECK (mode IN ('baseline','incremental')),
    CHECK ((generation=0 AND source_digest IS NULL AND captured_at IS NULL AND applied_at IS NULL AND mode IS NULL)
        OR (generation>0 AND source_digest IS NOT NULL AND captured_at IS NOT NULL AND applied_at IS NOT NULL AND mode IS NOT NULL)),
    PRIMARY KEY (source_url,tenant_id,project_id)
);

CREATE TABLE cmp_cmdb_consumer_assets (
    source_url text NOT NULL,
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    account_id text NOT NULL,
    region text NOT NULL,
    kind text NOT NULL,
    asset_id text NOT NULL,
    asset jsonb NOT NULL,
    PRIMARY KEY (source_url,tenant_id,project_id,account_id,region,kind,asset_id),
    FOREIGN KEY (source_url,tenant_id,project_id) REFERENCES cmp_cmdb_consumer_checkpoints
);
