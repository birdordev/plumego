SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_bucket_public_access_block (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    credential_revision bigint NOT NULL CHECK (credential_revision > 0),
    location text NOT NULL,
    state text NOT NULL CHECK (state IN ('enabled','partial','disabled')),
    refresh_started_at timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    PRIMARY KEY (scope_id,external_id),
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects ON DELETE CASCADE
);

ALTER TABLE cmp_inventory_schedules
    DROP CONSTRAINT cmp_inventory_schedules_kind_check,
    ADD CONSTRAINT cmp_inventory_schedules_kind_check CHECK (
        kind IN ('region','zone','instance','volume','network','subnet','security-group','image','security-group-rule',
                 'elastic-ip','snapshot','load-balancer','dns-zone','database-instance','object-bucket','cache-instance',
                 'kubernetes-cluster','kubernetes-node-pools','kubernetes-workloads','kubernetes-workload-watch','instance-idle',
                 'bare-metal','object-bucket-encryption','object-bucket-versioning','object-bucket-acl','object-bucket-public-access-block',
                 'database-backups','database-restore-windows')),
    ADD CONSTRAINT cmp_inventory_schedules_bucket_public_access_block_scope CHECK (
        kind<>'object-bucket-public-access-block' OR (region='global' AND target_id=''));
