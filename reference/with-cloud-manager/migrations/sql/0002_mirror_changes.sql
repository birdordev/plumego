SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_cmdb_reconciliations ADD COLUMN changes_available boolean NOT NULL DEFAULT false;

CREATE INDEX cmp_cmdb_retained_generations ON cmp_cmdb_reconciliations
    (source_url,tenant_id,project_id,generation DESC) WHERE changes_available;

CREATE TABLE cmp_cmdb_asset_changes (
    source_url text NOT NULL,
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    generation bigint NOT NULL,
    change_id bigint GENERATED ALWAYS AS IDENTITY (CACHE 32),
    action text NOT NULL CHECK (action IN ('upsert','remove')),
    account_id text NOT NULL,
    region text NOT NULL,
    kind text NOT NULL,
    asset_id text NOT NULL,
    asset jsonb,
    CHECK ((action='upsert')=(asset IS NOT NULL)),
    PRIMARY KEY (source_url,tenant_id,project_id,generation,change_id),
    FOREIGN KEY (source_url,tenant_id,project_id,generation) REFERENCES cmp_cmdb_reconciliations
        DEFERRABLE INITIALLY DEFERRED
);
