SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_kvm_hosts ADD COLUMN empty_inventory_sequence bigint,
    ADD COLUMN empty_inventory_revision bigint;

CREATE INDEX cmp_kvm_cold_migration_maintenance_source
    ON cmp_kvm_cold_migrations (tenant_id,project_id,site_id,source_host)
    WHERE status='pending' OR (status='approved' AND source_fence_generation>0 AND cleanup_at IS NULL);
CREATE INDEX cmp_kvm_cold_migration_maintenance_target
    ON cmp_kvm_cold_migrations (tenant_id,project_id,site_id,target_host) WHERE status='pending';
