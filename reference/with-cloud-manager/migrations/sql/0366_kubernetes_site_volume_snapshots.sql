SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_cluster_volume_snapshots (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    credential_revision bigint NOT NULL,
    refresh_started_at timestamptz NOT NULL,
    observed_at timestamptz NOT NULL,
    snapshot_id uuid NOT NULL DEFAULT gen_random_uuid(),
    snapshots jsonb NOT NULL CHECK (jsonb_typeof(snapshots)='array' AND jsonb_array_length(snapshots)<=512),
    PRIMARY KEY (scope_id,external_id),
    FOREIGN KEY (scope_id,external_id) REFERENCES cmp_inventory_objects ON DELETE CASCADE
);

ALTER TABLE cmp_inventory_schedules
    DROP CONSTRAINT cmp_inventory_schedules_kind_check,
    DROP CONSTRAINT cmp_inventory_schedules_target_check,
    ADD CONSTRAINT cmp_inventory_schedules_kind_check CHECK (
        kind IN ('region','zone','instance','volume','network','subnet','security-group','image','security-group-rule',
                 'elastic-ip','snapshot','load-balancer','dns-zone','database-instance','object-bucket','cache-instance',
                 'kubernetes-cluster','kubernetes-claims','kubernetes-services','kubernetes-ingresses','kubernetes-namespace-policies','kubernetes-workload-policies','kubernetes-network-policies','kubernetes-storage-classes','kubernetes-volume-snapshots','kubernetes-nodes','kubernetes-node-pools','kubernetes-workloads','kubernetes-workload-watch',
                 'instance-idle','bare-metal','object-bucket-encryption','object-bucket-versioning','object-bucket-acl',
                 'object-bucket-public-access-block','object-bucket-replication','database-backups','database-restore-windows','cache-backups')),
    ADD CONSTRAINT cmp_inventory_schedules_target_check CHECK (
        CASE WHEN kind IN ('kubernetes-claims','kubernetes-services','kubernetes-ingresses','kubernetes-namespace-policies','kubernetes-workload-policies','kubernetes-network-policies','kubernetes-storage-classes','kubernetes-volume-snapshots','kubernetes-nodes','kubernetes-node-pools','kubernetes-workloads','kubernetes-workload-watch','instance-idle',
                          'database-backups','database-restore-windows','cache-backups')
             THEN target_id ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$' ELSE target_id='' END);
