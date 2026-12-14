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
        'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','kubernetes_pod_namespace_threshold','docker_container_unhealthy','containerd_container_unhealthy','website_traffic_threshold','firewall_scan_detected','website_tls_health','linux_host_threshold','linux_host_detail_threshold','local_connector_offline','linux_host_sampling_stale','kubernetes_pod_source_stale','container_source_unhealthy','website_traffic_source_unhealthy','site_integrity_drift','site_integrity_unverified','firewall_scan_correlated','site_malware_detected','site_malware_unverified')) NOT VALID,
    ADD CONSTRAINT cmp_project_alert_pod_namespace_threshold_scope CHECK (
        rule <> 'kubernetes_pod_namespace_threshold' OR (asset_id IS NULL AND resource_kind='kubernetes-pod-namespace'
            AND source_status IN ('unhealthy','pending'))) NOT VALID,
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
            'bucket_replication_not_active','bucket_lifecycle_expiration_configured','bucket_retention_incomplete','kubernetes_pod_unhealthy','kubernetes_pod_namespace_threshold','docker_container_unhealthy','containerd_container_unhealthy','website_traffic_threshold','firewall_scan_detected','website_tls_health','linux_host_threshold','linux_host_detail_threshold','local_connector_offline','linux_host_sampling_stale','kubernetes_pod_source_stale','container_source_unhealthy','website_traffic_source_unhealthy','site_integrity_drift','site_integrity_unverified','site_malware_detected','site_malware_unverified')
            THEN resolution_reason IS NOT NULL AND resolution_reason IN ('aligned','monitoring_ended')
        WHEN resolved_at IS NOT NULL AND rule='firewall_scan_correlated'
            THEN resolution_reason IS NOT NULL AND resolution_reason='monitoring_ended'
        ELSE resolution_reason IS NULL END
    ) NOT VALID;

CREATE TABLE cmp_pod_namespace_threshold_rules (
    tenant_id text NOT NULL,
    project_id text NOT NULL,
    cluster_id text NOT NULL,
    namespace text NOT NULL,
    condition text NOT NULL CHECK (condition IN ('unhealthy','pending')),
    enabled boolean NOT NULL,
    minimum_pods integer NOT NULL CHECK (minimum_pods BETWEEN 1 AND 10000),
    duration_minutes integer NOT NULL CHECK (duration_minutes BETWEEN 1 AND 60),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (tenant_id,project_id,cluster_id,namespace,condition),
    FOREIGN KEY (tenant_id,project_id,cluster_id,namespace) REFERENCES cmp_pod_monitor_scopes ON DELETE CASCADE
);

ALTER TABLE cmp_pod_monitor_scopes ADD COLUMN threshold_observed_since timestamptz;

CREATE FUNCTION cmp_pod_threshold_track_observation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.observed_at IS NULL THEN
        NEW.threshold_observed_since := NULL;
    ELSIF OLD.threshold_observed_since IS NULL OR OLD.observed_at IS NULL
        OR NEW.observed_at > OLD.observed_at + interval '3 minutes'
        OR NEW.observed_at < OLD.observed_at THEN
        NEW.threshold_observed_since := NEW.observed_at;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER cmp_pod_threshold_observation
    BEFORE UPDATE OF observed_at ON cmp_pod_monitor_scopes
    FOR EACH ROW EXECUTE FUNCTION cmp_pod_threshold_track_observation();
