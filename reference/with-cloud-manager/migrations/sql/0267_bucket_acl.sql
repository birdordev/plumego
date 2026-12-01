SET LOCAL lock_timeout = '2s';

CREATE TABLE cmp_bucket_acl (
    scope_id bigint NOT NULL,
    external_id text NOT NULL,
    credential_revision bigint NOT NULL CHECK (credential_revision > 0),
    location text NOT NULL,
    state text NOT NULL CHECK (state IN ('no_public_grant','public_read','public_write','public_admin')),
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
                 'bare-metal','object-bucket-encryption','object-bucket-versioning','object-bucket-acl','database-backups','database-restore-windows')),
    ADD CONSTRAINT cmp_inventory_schedules_bucket_acl_scope CHECK (
        kind<>'object-bucket-acl' OR (region='global' AND target_id=''));

ALTER TABLE cmp_project_alerts DROP CONSTRAINT cmp_project_alerts_rule_check,
    ADD CONSTRAINT cmp_project_alerts_rule_check CHECK (rule IN (
        'operation_review','operation_delayed','scan_failures','scan_stale','billing_budget_warning','billing_budget_exceeded',
        'bucket_encryption_unconfigured','bucket_versioning_inactive','tag_noncompliant',
        'operation_queue_recovery','operation_queue_anomaly','database_backup_coverage','database_restore_coverage',
        'instance_power_drift','bucket_acl_public')) NOT VALID;
