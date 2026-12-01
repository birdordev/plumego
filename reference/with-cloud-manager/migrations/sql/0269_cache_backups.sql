SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_cache_backups (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    product text NOT NULL,
    credential_revision bigint NOT NULL CHECK (credential_revision > 0),
    refresh_started_at timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    window_start timestamptz NOT NULL,
    window_end timestamptz NOT NULL,
    backups jsonb NOT NULL CHECK (jsonb_typeof(backups)='array' AND jsonb_array_length(backups)<=5000),
    CHECK (window_start < window_end),
    PRIMARY KEY (scope_id,external_id),
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects ON DELETE CASCADE
);

ALTER TABLE cmp_inventory_schedules
    DROP CONSTRAINT cmp_inventory_schedules_kind_check,
    DROP CONSTRAINT cmp_inventory_schedules_target_check,
    ADD CONSTRAINT cmp_inventory_schedules_kind_check CHECK (
        kind IN ('region','zone','instance','volume','network','subnet','security-group','image','security-group-rule',
                 'elastic-ip','snapshot','load-balancer','dns-zone','database-instance','object-bucket','cache-instance',
                 'kubernetes-cluster','kubernetes-node-pools','kubernetes-workloads','kubernetes-workload-watch','instance-idle',
                 'bare-metal','object-bucket-encryption','object-bucket-versioning','object-bucket-acl','object-bucket-public-access-block',
                 'database-backups','database-restore-windows','cache-backups')),
    ADD CONSTRAINT cmp_inventory_schedules_target_check CHECK (
        CASE WHEN kind IN ('kubernetes-node-pools','kubernetes-workloads','kubernetes-workload-watch','instance-idle',
                          'database-backups','database-restore-windows','cache-backups')
             THEN target_id ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$' ELSE target_id='' END),
    ADD CONSTRAINT cmp_inventory_schedules_cache_backup_scope CHECK (kind<>'cache-backups' OR (region<>'' AND region<>'global'));

CREATE INDEX cmp_inventory_schedule_cache_backup_items ON cmp_inventory_schedules (tenant_id,account_id,schedule_id)
    WHERE kind='cache-backups';
