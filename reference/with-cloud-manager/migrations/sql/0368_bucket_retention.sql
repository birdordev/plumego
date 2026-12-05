SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_bucket_retention (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    credential_revision bigint NOT NULL CHECK (credential_revision > 0),
    location text NOT NULL,
    state jsonb NOT NULL CHECK (jsonb_typeof(state)='object'),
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
                 'kubernetes-cluster','kubernetes-claims','kubernetes-services','kubernetes-ingresses','kubernetes-namespace-policies','kubernetes-workload-policies','kubernetes-network-policies','kubernetes-storage-classes','kubernetes-volume-snapshots','kubernetes-nodes','kubernetes-node-pools','kubernetes-workloads','kubernetes-workload-watch',
                 'instance-idle','bare-metal','object-bucket-encryption','object-bucket-versioning','object-bucket-acl',
                 'object-bucket-public-access-block','object-bucket-replication','object-bucket-lifecycle','object-bucket-retention','database-backups','database-restore-windows','cache-backups')),
    ADD CONSTRAINT cmp_inventory_schedules_bucket_retention_scope CHECK (
        kind<>'object-bucket-retention' OR (region='global' AND target_id=''));
