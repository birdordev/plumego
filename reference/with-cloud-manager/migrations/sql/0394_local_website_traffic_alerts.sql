SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_alerts
    DROP CONSTRAINT cmp_project_alerts_rule_check,
    DROP CONSTRAINT cmp_project_alert_resolution_reason,
    DROP CONSTRAINT cmp_project_alert_bound_asset,
    ADD CONSTRAINT cmp_project_alerts_rule_check CHECK (rule IN (
        'operation_review','operation_delayed','scan_failures','scan_stale','billing_budget_warning','billing_budget_exceeded',
        'bucket_encryption_unconfigured','bucket_versioning_inactive','tag_noncompliant',
        'operation_queue_recovery','operation_queue_anomaly','database_backup_coverage','database_restore_coverage',
        'instance_power_drift','bucket_acl_public','cache_backup_coverage','bucket_public_access_block_incomplete',
        'bare_metal_health','kubernetes_node_not_ready','kubernetes_node_condition','bare_metal_storage_health',
        'bare_metal_fan_health','bare_metal_power_supply_health','bare_metal_temperature_health','bare_metal_memory_health','bare_metal_processor_health','kubernetes_deployment_rollout_deadline','kubernetes_job_failed',
        'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','docker_container_unhealthy','containerd_container_unhealthy','website_traffic_threshold')) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_bound_asset CHECK (
        CASE
            WHEN rule='instance_power_drift' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='instance'
            WHEN rule='cache_backup_coverage' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='cache-instance'
            WHEN rule IN ('bare_metal_health','bare_metal_storage_health',
            'bare_metal_fan_health','bare_metal_power_supply_health','bare_metal_temperature_health','bare_metal_memory_health','bare_metal_processor_health')
                THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='bare-metal' AND source_status IN ('warning','critical')
            WHEN rule='kubernetes_node_not_ready' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='kubernetes-cluster'
                AND source_status='not_ready'
            WHEN rule='kubernetes_node_condition' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='kubernetes-cluster'
                AND source_status IN ('memory_pressure','disk_pressure','pid_pressure','network_unavailable')
            WHEN rule='kubernetes_deployment_rollout_deadline' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='kubernetes-cluster'
                AND source_status='deadline_exceeded'
            WHEN rule='kubernetes_job_failed' THEN asset_id IS NOT NULL AND asset_id<>'' AND resource_kind='kubernetes-cluster'
                AND source_status IN ('backoff_limit_exceeded','deadline_exceeded','pod_failure_policy','failed')
            WHEN rule='kubernetes_pod_unhealthy' THEN asset_id IS NULL AND resource_kind='kubernetes-pod' AND source_status='unhealthy'
            WHEN rule='docker_container_unhealthy' THEN asset_id IS NULL AND resource_kind='docker-container' AND source_status='unhealthy'
            WHEN rule='containerd_container_unhealthy' THEN asset_id IS NULL AND resource_kind='containerd-container' AND source_status='unhealthy'
            WHEN rule='website_traffic_threshold' THEN asset_id IS NULL AND resource_kind='website-traffic'
                AND source_status IN ('client_error_rate','server_error_rate','slow_request_rate')
            ELSE asset_id IS NULL
        END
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
            'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','docker_container_unhealthy','containerd_container_unhealthy','website_traffic_threshold')
            THEN resolution_reason IS NOT NULL AND resolution_reason IN ('aligned','monitoring_ended')
        ELSE resolution_reason IS NULL END
    ) NOT VALID;

CREATE TABLE cmp_local_website_traffic_rules (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    connector_id text NOT NULL,
    site_id text NOT NULL,
    metric text NOT NULL CHECK (metric IN ('client_error_rate','server_error_rate','slow_request_rate')),
    enabled boolean NOT NULL,
    window_minutes integer NOT NULL CHECK (window_minutes BETWEEN 5 AND 60),
    minimum_requests integer NOT NULL CHECK (minimum_requests BETWEEN 1 AND 1000000),
    threshold_bp integer NOT NULL CHECK (threshold_bp BETWEEN 1 AND 10000),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id,project_id,connector_id,site_id,metric),
    FOREIGN KEY (tenant_id,project_id,connector_id,site_id)
        REFERENCES cmp_local_website_traffic_sources (tenant_id,project_id,connector_id,site_id) ON DELETE CASCADE
);
