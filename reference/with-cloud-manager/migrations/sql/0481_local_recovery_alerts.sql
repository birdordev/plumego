SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_alerts
    DROP CONSTRAINT cmp_project_alerts_rule_check,
    DROP CONSTRAINT cmp_project_alert_resolution_reason,
    ADD CONSTRAINT cmp_project_alerts_rule_check CHECK (rule IN (
        'operation_review','operation_delayed','scan_failures','scan_stale','billing_budget_warning','billing_budget_exceeded',
        'bucket_encryption_unconfigured','bucket_versioning_inactive','tag_noncompliant',
        'operation_queue_recovery','operation_queue_anomaly','database_backup_coverage','database_restore_coverage',
        'instance_power_drift','bucket_acl_public','cache_backup_coverage','bucket_public_access_block_incomplete',
        'bare_metal_health','kubernetes_node_not_ready','kubernetes_node_condition','bare_metal_storage_health',
        'bare_metal_fan_health','bare_metal_power_supply_health','bare_metal_temperature_health','bare_metal_memory_health','bare_metal_processor_health','kubernetes_deployment_rollout_deadline','kubernetes_job_failed',
        'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','kubernetes_pod_namespace_threshold','docker_container_unhealthy','containerd_container_unhealthy','container_group_threshold','website_traffic_threshold','firewall_scan_detected','website_tls_health','linux_host_threshold','linux_host_detail_threshold','linux_host_pressure_threshold','local_connector_offline','linux_host_sampling_stale','kubernetes_pod_source_stale','container_source_unhealthy','website_traffic_source_unhealthy','site_integrity_drift','site_integrity_unverified','firewall_scan_correlated','site_malware_detected','site_malware_unverified','local_protection_schedule_unhealthy','local_mysql_binlog_archive_unhealthy','local_postgres_wal_archive_unhealthy','local_recovery_objectives_unhealthy')) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_recovery_scope CHECK (
        rule <> 'local_recovery_objectives_unhealthy' OR (
            asset_id IS NULL AND resource_kind='site-recovery' AND account_id='' AND region=''
            AND subject_id ~ '^[A-Za-z0-9_.-]+/site-[a-z-]+/[A-Za-z0-9_.-]+$'
            AND source_status IN ('missed','unmeasured'))
    ) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_resolution_reason CHECK (
        CASE WHEN resolved_at IS NOT NULL AND rule IN ('scan_failures','scan_stale')
            THEN resolution_reason IS NULL OR resolution_reason IN ('aligned','monitoring_ended')
        WHEN resolved_at IS NOT NULL AND rule IN ('bare_metal_health','bare_metal_storage_health',
            'bare_metal_fan_health','bare_metal_power_supply_health','bare_metal_temperature_health','bare_metal_memory_health','bare_metal_processor_health')
            THEN resolution_reason IS NOT NULL AND resolution_reason IN ('aligned','monitoring_ended','severity_changed')
        WHEN resolved_at IS NOT NULL AND rule='kubernetes_job_failed'
            THEN resolution_reason IS NOT NULL AND resolution_reason='monitoring_ended'
        WHEN resolved_at IS NOT NULL AND rule IN ('instance_power_drift','cache_backup_coverage',
            'bucket_public_access_block_incomplete','kubernetes_node_not_ready','kubernetes_node_condition','kubernetes_deployment_rollout_deadline',
            'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','kubernetes_pod_namespace_threshold','docker_container_unhealthy','containerd_container_unhealthy','container_group_threshold','website_traffic_threshold','firewall_scan_detected','website_tls_health','linux_host_threshold','linux_host_detail_threshold','linux_host_pressure_threshold','local_connector_offline','linux_host_sampling_stale','kubernetes_pod_source_stale','container_source_unhealthy','website_traffic_source_unhealthy','site_integrity_drift','site_integrity_unverified','site_malware_detected','site_malware_unverified','local_protection_schedule_unhealthy','local_mysql_binlog_archive_unhealthy','local_postgres_wal_archive_unhealthy','local_recovery_objectives_unhealthy')
            THEN resolution_reason IS NOT NULL AND resolution_reason IN ('aligned','monitoring_ended')
        WHEN resolved_at IS NOT NULL AND rule='firewall_scan_correlated'
            THEN resolution_reason IS NOT NULL AND resolution_reason='monitoring_ended'
        ELSE resolution_reason IS NULL END
    ) NOT VALID;

CREATE INDEX cmp_local_recovery_dispatch ON cmp_local_operations
    (tenant_id,project_id,connector_id,(plan->>'kind'),(plan->>'target'),dispatch_at DESC,operation_id COLLATE "C" DESC)
    WHERE dispatch_at IS NOT NULL AND status IN ('succeeded','rejected') AND (plan->>'kind' IN ('site-recovery-drill','site-pvc-recovery','site-postgres-pitr','site-mysql-pitr',
            'site-clickhouse-keeper','site-clickhouse-restore','site-cache-aof-restore',
            'site-postgres-restore','site-postgres-stream-restore','site-mysql-restore')
            OR (plan->>'kind'='site-project-release' AND plan->>'action'='restore-data'));

CREATE VIEW cmp_local_recovery_results AS
    SELECT tenant_id,project_id,connector_id,operation_id,status,created_at,approved_until,dispatch_at,plan,receipt,
        evidence.proof, CASE
            WHEN plan->>'kind' IN ('site-postgres-restore','site-postgres-stream-restore','site-mysql-restore')
                THEN 'unbudgeted'
            WHEN CASE WHEN plan->>'kind'='site-project-release'
                THEN (NULLIF(plan->>'manifest','')::jsonb #>> '{data_restore,objectives,max_rto_ms}') IS NULL
                ELSE false END
                THEN 'unbudgeted'
            WHEN jsonb_typeof(evidence.proof)='object' AND status='succeeded'
                AND receipt->>'state' IN ('restored','data_restored') THEN 'met'
            WHEN jsonb_typeof(evidence.proof)='object' AND status='rejected'
                AND receipt->>'state'='recovery_objectives_missed' THEN 'missed'
            WHEN status IN ('requested','approved','claimed','uncertain') THEN 'pending'
            ELSE 'unmeasured'
        END AS outcome
    FROM cmp_local_operations
    CROSS JOIN LATERAL (VALUES (
        receipt -> CASE plan->>'kind'
            WHEN 'site-recovery-drill' THEN 'recovery'
            WHEN 'site-pvc-recovery' THEN 'pvc_recovery'
            WHEN 'site-postgres-pitr' THEN 'postgres_pitr'
            WHEN 'site-mysql-pitr' THEN 'mysql_pitr'
            WHEN 'site-clickhouse-keeper' THEN 'clickhouse_keeper'
            WHEN 'site-clickhouse-restore' THEN 'clickhouse_restore'
            WHEN 'site-cache-aof-restore' THEN 'cache_aof_restore'
            WHEN 'site-project-release' THEN 'project_data_restore'
        END
    )) AS evidence(proof)
    WHERE (plan->>'kind' IN ('site-recovery-drill','site-pvc-recovery','site-postgres-pitr','site-mysql-pitr',
            'site-clickhouse-keeper','site-clickhouse-restore','site-cache-aof-restore',
            'site-postgres-restore','site-postgres-stream-restore','site-mysql-restore')
            OR (plan->>'kind'='site-project-release' AND plan->>'action'='restore-data'));
