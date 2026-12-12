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
        'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','docker_container_unhealthy','containerd_container_unhealthy','website_traffic_threshold','firewall_scan_detected','website_tls_health')) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_website_tls_scope CHECK (
        rule <> 'website_tls_health' OR (asset_id IS NULL AND resource_kind='website-certificate'
            AND source_status IN ('expires_soon','tls_unavailable','https_unhealthy','monitor_unavailable'))) NOT VALID,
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
            'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','docker_container_unhealthy','containerd_container_unhealthy','website_traffic_threshold','firewall_scan_detected','website_tls_health')
            THEN resolution_reason IS NOT NULL AND resolution_reason IN ('aligned','monitoring_ended')
        ELSE resolution_reason IS NULL END
    ) NOT VALID;


CREATE TABLE cmp_local_website_certificates (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    source text NOT NULL CHECK (source ~ '^[a-z0-9][a-z0-9-]{0,39}$'),
    minimum_hours integer NOT NULL CHECK (minimum_hours BETWEEN 1 AND 2160),
    last_attempt timestamptz NOT NULL,
    checked_at timestamptz,
    available boolean NOT NULL,
    gateway text NOT NULL DEFAULT '',
    version text NOT NULL DEFAULT '',
    sites jsonb NOT NULL DEFAULT '[]',
    PRIMARY KEY (tenant_id,project_id,connector_id,source),
    FOREIGN KEY (tenant_id,project_id,connector_id) REFERENCES cmp_local_connectors ON DELETE CASCADE,
    CHECK (jsonb_typeof(sites) = 'array' AND jsonb_array_length(sites) <= 24),
    CHECK (NOT available OR checked_at = last_attempt),
    CHECK (checked_at IS NOT NULL OR (NOT available AND gateway = '' AND version = '' AND sites = '[]'))
);
