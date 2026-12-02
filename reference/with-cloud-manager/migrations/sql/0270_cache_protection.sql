SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_cache_backups
    ADD COLUMN coverage_refresh_started_at timestamptz,
    ADD COLUMN coverage_ready_at timestamptz,
    ADD COLUMN coverage_expires_at timestamptz,
    ADD CONSTRAINT cmp_cache_backups_coverage_projection CHECK (
        (coverage_refresh_started_at IS NOT NULL OR coverage_ready_at IS NULL)
        AND (coverage_expires_at IS NULL OR (coverage_ready_at IS NOT NULL AND coverage_expires_at >= coverage_ready_at))
    ) NOT VALID;

ALTER TABLE cmp_project_alerts
    DROP CONSTRAINT cmp_project_alerts_rule_check,
    DROP CONSTRAINT cmp_project_alert_power_asset,
    DROP CONSTRAINT cmp_project_alert_resolution_reason,
    ADD CONSTRAINT cmp_project_alerts_rule_check CHECK (rule IN (
        'operation_review','operation_delayed','scan_failures','scan_stale','billing_budget_warning','billing_budget_exceeded',
        'bucket_encryption_unconfigured','bucket_versioning_inactive','tag_noncompliant',
        'operation_queue_recovery','operation_queue_anomaly','database_backup_coverage','database_restore_coverage',
        'instance_power_drift','bucket_acl_public','cache_backup_coverage')) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_bound_asset CHECK (
        CASE rule
            WHEN 'instance_power_drift' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='instance'
            WHEN 'cache_backup_coverage' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='cache-instance'
            ELSE asset_id IS NULL
        END
    ) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_resolution_reason CHECK (
        CASE WHEN resolved_at IS NOT NULL AND rule IN ('instance_power_drift','cache_backup_coverage')
            THEN resolution_reason IS NOT NULL AND resolution_reason IN ('aligned','monitoring_ended')
        ELSE resolution_reason IS NULL END
    ) NOT VALID;
