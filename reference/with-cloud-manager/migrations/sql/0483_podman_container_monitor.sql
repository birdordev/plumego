SET LOCAL lock_timeout = '2s';

ALTER TABLE cmp_project_alerts
    DROP CONSTRAINT cmp_project_alert_bound_asset,
    DROP CONSTRAINT cmp_project_alerts_rule_check,
    DROP CONSTRAINT cmp_project_alert_resolution_reason,
    ADD CONSTRAINT cmp_project_alerts_rule_check CHECK (rule IN (
        'operation_review','operation_delayed','scan_failures','scan_stale','billing_budget_warning','billing_budget_exceeded',
        'bucket_encryption_unconfigured','bucket_versioning_inactive','tag_noncompliant',
        'operation_queue_recovery','operation_queue_anomaly','database_backup_coverage','database_restore_coverage',
        'instance_power_drift','bucket_acl_public','cache_backup_coverage','bucket_public_access_block_incomplete',
        'bare_metal_health','kubernetes_node_not_ready','kubernetes_node_condition','bare_metal_storage_health',
        'bare_metal_fan_health','bare_metal_power_supply_health','bare_metal_temperature_health','bare_metal_memory_health','bare_metal_processor_health','kubernetes_deployment_rollout_deadline','kubernetes_job_failed',
        'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','kubernetes_pod_namespace_threshold','docker_container_unhealthy','containerd_container_unhealthy','podman_container_unhealthy','container_group_threshold','website_traffic_threshold','firewall_scan_detected','website_tls_health','linux_host_threshold','linux_host_detail_threshold','linux_host_pressure_threshold','local_connector_offline','linux_host_sampling_stale','kubernetes_pod_source_stale','container_source_unhealthy','website_traffic_source_unhealthy','site_integrity_drift','site_integrity_unverified','firewall_scan_correlated','site_malware_detected','site_malware_unverified','local_protection_schedule_unhealthy','local_mysql_binlog_archive_unhealthy','local_postgres_wal_archive_unhealthy','local_recovery_objectives_unhealthy')) NOT VALID,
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
            WHEN rule='podman_container_unhealthy' THEN asset_id IS NULL AND resource_kind='podman-container' AND source_status='unhealthy'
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
            'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','kubernetes_pod_namespace_threshold','docker_container_unhealthy','containerd_container_unhealthy','podman_container_unhealthy','container_group_threshold','website_traffic_threshold','firewall_scan_detected','website_tls_health','linux_host_threshold','linux_host_detail_threshold','linux_host_pressure_threshold','local_connector_offline','linux_host_sampling_stale','kubernetes_pod_source_stale','container_source_unhealthy','website_traffic_source_unhealthy','site_integrity_drift','site_integrity_unverified','site_malware_detected','site_malware_unverified','local_protection_schedule_unhealthy','local_mysql_binlog_archive_unhealthy','local_postgres_wal_archive_unhealthy','local_recovery_objectives_unhealthy')
            THEN resolution_reason IS NOT NULL AND resolution_reason IN ('aligned','monitoring_ended')
        WHEN resolved_at IS NOT NULL AND rule='firewall_scan_correlated'
            THEN resolution_reason IS NOT NULL AND resolution_reason='monitoring_ended'
        ELSE resolution_reason IS NULL END
    ) NOT VALID;

ALTER TABLE cmp_container_monitor_sources
    DROP CONSTRAINT cmp_container_monitor_runtime,
    ADD CONSTRAINT cmp_container_monitor_runtime CHECK (
        (runtime='podman' AND runtime_namespace='' AND colima='') OR
        (runtime='docker' AND runtime_namespace='') OR
        (runtime='containerd' AND runtime_namespace<>'' AND colima<>'')
    );
