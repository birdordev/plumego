import { workloadSourceRule, workloadSourceRules } from './workload-source'
import { translate } from '@/shared/i18n/runtime'
import { hostThresholdDefinition, isHostThresholdAlert } from './rules/host/labels'
import { podNamespaceThresholdRule, podThresholdLabel } from './rules/pod/labels'
import { containerThresholdAlertRule } from './rules/container/labels'
import { bareMetalAlertLabels, bareMetalAlertSource, bareMetalAlertTitles } from './bare-metal-labels'

export const bucketDataProtectionFindings: Readonly<Partial<Record<string, string>>> = {
  bucket_replication_not_active: 'replication_not_active',
  bucket_lifecycle_expiration_configured: 'lifecycle_expiration_configured',
  bucket_retention_incomplete: 'retention_incomplete',
}

const trafficAlertSources: Readonly<Partial<Record<string, string>>> = {
  client_error_rate: translate('traffic.rule_client_error_rate'),
  server_error_rate: translate('traffic.rule_server_error_rate'),
  slow_request_rate: translate('traffic.rule_slow_request_rate'),
}

export function websiteTLSAlertSource(rule: string, source: string | undefined) {
  if (rule !== 'website_tls_health' || !source) return undefined
  const reasons: Readonly<Partial<Record<string, string>>> = {
    expires_soon: translate('certificates.expires_soon'),
    tls_unavailable: translate('certificates.tls_unavailable'),
    https_unhealthy: translate('certificates.https_unhealthy'),
    monitor_unavailable: translate('certificates.monitor_unavailable'),
  }
  return reasons[source]
}

const monitorFreshnessLabels = {
  local_connector_offline: translate('freshness.connector_offline'),
  linux_host_sampling_stale: translate('freshness.host_sampling_stale'),
}

export function monitorFreshnessLabel(rule: string) {
  return Object.hasOwn(monitorFreshnessLabels, rule) ? monitorFreshnessLabels[rule as keyof typeof monitorFreshnessLabels] : undefined
}

const repositoryAlertRule = 'local_repository_unhealthy'
export const protectionScheduleAlertRule = 'local_protection_schedule_unhealthy'
export const mysqlArchiveAlertRule = 'local_mysql_binlog_archive_unhealthy'
export const recoveryOverdueRule = 'local_recovery_overdue'
export const recoveryAlertRule = 'local_recovery_objectives_unhealthy'

export function recoveryAlertSource(rule: string, source?: string) {
  if (rule === recoveryOverdueRule) return translate('recovery_ledger.overdue_hint')
  if (rule !== recoveryAlertRule) return
  if (source === 'missed') return translate('delivery.recovery_objectives_missed')
  if (source === 'unmeasured') return translate('recovery_ledger.missing_readback')
  return translate('recovery_ledger.alert')
}

const postgresWALAlertRule = 'local_postgres_wal_archive_unhealthy'

export function siteProtectionKind(rule: string) {
  if (rule === protectionScheduleAlertRule || rule === repositoryAlertRule) return translate('protection_status.title')
  if (rule === mysqlArchiveAlertRule) return translate('mysql_archive.title')
  if (rule === postgresWALAlertRule) return translate('postgres_wal.title')
}

const repositoryAlertReasons: Readonly<Partial<Record<string, string>>> = {
  audit_failed: translate('protection_status.audit_failed'),
  audit_stale: translate('protection_status.audit_stale'),
  snapshot_count: translate('protection_status.snapshot_count'),
  snapshot_bytes: translate('protection_status.byte_limit'),
  protection_blocked: translate('protection_status.protection_blocked'),
  unverified: translate('protection_status.unverified'),
  reclaim_blocked: translate('protection_status.reclaim_blocked'),
}

const protectionScheduleAlertReasons: Readonly<Partial<Record<string, string>>> = {
  interrupted: translate('protection_status.interrupted'),
  capture_failed: translate('protection_status.capture_failed'),
  snapshot_count: translate('protection_status.snapshot_count'),
  snapshot_bytes: translate('protection_status.snapshot_bytes'),
  remote_failed: translate('protection_status.remote_failed'),
  overdue: translate('protection_status.overdue'),
}

const mysqlArchiveAlertReasons: Readonly<Partial<Record<string, string>>> = {
  missing: translate('mysql_archive.missing'),
  unreadable: translate('mysql_archive.unreadable'),
  failed: translate('mysql_archive.failed'),
  stale: translate('mysql_archive.stale'),
  lagging: translate('mysql_archive.lagging'),
}

const postgresWALAlertReasons: Readonly<Partial<Record<string, string>>> = {
  unavailable: translate('postgres_wal.unavailable'),
  disabled: translate('postgres_wal.disabled'),
  failed: translate('postgres_wal.failed'),
  stale: translate('postgres_wal.stale'),
  lagging: translate('postgres_wal.lagging'),
  archive_unverified: translate('postgres_wal.archive_unverified'),
}

export function siteProtectionAlertReason(rule: string, source?: string) {
  if (!source) return
  if (rule === repositoryAlertRule) return repositoryAlertReasons[source]
  if (rule === protectionScheduleAlertRule) return protectionScheduleAlertReasons[source]
  if (rule === mysqlArchiveAlertRule) return mysqlArchiveAlertReasons[source]
  if (rule === postgresWALAlertRule) return postgresWALAlertReasons[source]
}

const projectAlertRules = {
  ...monitorFreshnessLabels,
  ...workloadSourceRules,
  linux_host_threshold: translate('host_threshold.title'),
  linux_host_detail_threshold: translate('host_threshold.detail'),
  linux_host_pressure_threshold: translate('host_threshold.pressure'),
  website_tls_health: translate('certificates.alert_rule'),
  [repositoryAlertRule]: translate('protection_status.repository_alert'),
  [protectionScheduleAlertRule]: translate('protection_status.alert'),
  [mysqlArchiveAlertRule]: translate('mysql_archive.alert'),
  [recoveryOverdueRule]: translate('recovery_ledger.overdue'),
  [recoveryAlertRule]: translate('recovery_ledger.alert'),
  [postgresWALAlertRule]: translate('postgres_wal.alert'),
  website_traffic_source_unhealthy: translate('website_health.alert'),
  website_traffic_threshold: translate('traffic.threshold_alert'),
  firewall_scan_detected: translate('firewall.scan_detected'),
  firewall_scan_correlated: translate('scan_correlation.alert'),
  site_integrity_drift: translate('integrity.drift'),
  site_integrity_unverified: translate('integrity.unverified'),
  site_malware_detected: translate('site_malware.detected'),
  site_malware_unverified: translate('site_malware.unverified'),
  operation_review: translate('ui.operation_pending_review'),
  operation_delayed: translate('ui.operation_timed_out'),
  operation_queue_recovery: translate('ui.leases_to_take_over_backlog'),
  operation_queue_anomaly: translate('ui.operation_queue_anomaly'),
  scan_failures: translate('ui.repeated_inventory_failures'),
  scan_stale: translate('ui.inventory_data_is_stale'),
  bucket_encryption_unconfigured: translate('ui.object_drums_are_not_configured_for_default_encryption'),
  bucket_versioning_inactive: translate('ui.drum_version_control_not_enabled'),
  bucket_acl_public: translate('ui.bucket_acl_public'),
  bucket_public_access_block_incomplete: translate('ui.bucket_public_access_block_incomplete'),
  bucket_replication_not_active: translate('ui.bucket_protection_replication_not_active'),
  bucket_lifecycle_expiration_configured: translate('ui.bucket_protection_lifecycle_expiration_configured'),
  bucket_retention_incomplete: translate('ui.bucket_protection_retention_flagged'),
  cache_backup_coverage: translate('ui.cache_protection_alert'),
  database_backup_coverage: translate('ui.insufficient_database_backup_security'),
  database_restore_coverage: translate('ui.database_restoration_window_is_not_secure_enough'),
  tag_noncompliant: translate('ui.missing_required_tags'),
  instance_power_drift: translate('ui.project_instance_power_drift'),
  ...bareMetalAlertTitles,
  kubernetes_node_not_ready: translate('ui.kubernetes_node_not_ready'),
  kubernetes_node_condition: translate('ui.kubernetes_node_condition'),
  kubernetes_deployment_rollout_deadline: translate('ui.kubernetes_deployment_rollout_deadline'),
  kubernetes_job_failed: translate('ui.kubernetes_job_failed'),
  kubernetes_pod_unhealthy: translate('pod.alert_unhealthy'),
  [podNamespaceThresholdRule]: translate('pod_threshold.title'),
  [containerThresholdAlertRule]: translate('container_threshold.title'),
  docker_container_unhealthy: translate('container_monitor.alert_unhealthy'),
  podman_container_unhealthy: translate('container_monitor.alert_podman_unhealthy'),
  containerd_container_unhealthy: translate('container_monitor.alert_containerd_unhealthy'),
}

const billingAlertRules = {
  billing_budget_warning: translate('ui.budget_early_warning'),
  billing_budget_exceeded: translate('ui.reached_budget_level'),
}

export const alertRules: Readonly<Partial<Record<string, string>>> = { ...projectAlertRules, ...billingAlertRules }

export const projectAlertOptions = Object.entries(projectAlertRules)
export const billingAlertOptions = Object.entries(billingAlertRules)

export function isSiteIntegrityAlert(rule: string) {
  return rule === 'site_integrity_drift' || rule === 'site_integrity_unverified'
}

export function siteMalwareAlertLabel(rule: string, source?: string) {
  if (rule === 'site_malware_detected') return translate('site_malware.detected')
  if (rule === 'site_malware_unverified') {
    return source === 'stale' ? translate('site_malware.stale') : translate('site_malware.unverified')
  }
}

export function alertResolutionLabel(rule: string, reason: string | undefined) {
  if (workloadSourceRule(rule)) {
    if (reason === 'aligned') return translate('workload_source.recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (monitorFreshnessLabel(rule)) {
    if (reason === 'aligned') return rule === 'local_connector_offline'
      ? translate('freshness.connector_recovered') : translate('freshness.host_sampling_recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (isHostThresholdAlert(rule)) {
    if (reason === 'aligned') return translate('host_threshold.recovered')
    if (reason === 'monitoring_ended') return translate('host_threshold.ended')
  }
  if (rule === 'scan_failures' || rule === 'scan_stale') {
    if (reason === 'aligned') return translate('ui.inventory_collection_restored')
    if (reason === 'monitoring_ended') return translate('ui.power_alert_monitoring_ended')
  }
  if (rule === 'kubernetes_node_not_ready') {
    if (reason === 'aligned') return translate('ui.kubernetes_node_ready_again')
    if (reason === 'monitoring_ended') return translate('ui.kubernetes_node_monitoring_ended')
  }
  if (rule === 'kubernetes_node_condition') {
    if (reason === 'aligned') return translate('ui.kubernetes_node_condition_recovered')
    if (reason === 'monitoring_ended') return translate('ui.kubernetes_node_monitoring_ended')
  }
  if (rule === 'kubernetes_deployment_rollout_deadline') {
    if (reason === 'aligned') return translate('ui.kubernetes_deployment_rollout_recovered')
    if (reason === 'monitoring_ended') return translate('ui.kubernetes_workload_monitoring_ended')
  }
  if (rule === 'kubernetes_job_failed' && reason === 'monitoring_ended') return translate('ui.kubernetes_workload_monitoring_ended')
  if (rule === 'kubernetes_pod_unhealthy') {
    if (reason === 'aligned') return translate('pod.alert_aligned')
    if (reason === 'monitoring_ended') return translate('pod.alert_monitoring_ended')
  }
  if (rule === podNamespaceThresholdRule) {
    if (reason === 'aligned') return translate('pod_threshold.aligned')
    if (reason === 'monitoring_ended') return translate('pod.alert_monitoring_ended')
  }
  if (rule === containerThresholdAlertRule) {
    if (reason === 'aligned') return translate('container_threshold.aligned')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === recoveryOverdueRule) {
    if (reason === 'aligned') return translate('recovery_ledger.overdue_closed')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === recoveryAlertRule) {
    if (reason === 'aligned') return translate('recovery_ledger.objectives_met')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === repositoryAlertRule) {
    if (reason === 'aligned') return translate('protection_status.audit_recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === protectionScheduleAlertRule) {
    if (reason === 'aligned') return translate('protection_status.recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === mysqlArchiveAlertRule) {
    if (reason === 'aligned') return translate('mysql_archive.recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === postgresWALAlertRule) {
    if (reason === 'aligned') return translate('postgres_wal.recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === 'website_traffic_source_unhealthy') {
    if (reason === 'aligned') return translate('website_health.recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === 'website_traffic_threshold') {
    if (reason === 'aligned') return translate('traffic.rule_recovered')
    if (reason === 'monitoring_ended') return translate('traffic.rule_ended')
  }
  if (rule === 'website_tls_health') {
    if (reason === 'aligned') return translate('certificates.recovered')
    if (reason === 'monitoring_ended') return translate('certificates.ended')
  }
  if (siteMalwareAlertLabel(rule) !== undefined) {
    if (reason === 'aligned') return translate('site_malware.recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (isSiteIntegrityAlert(rule)) {
    if (reason === 'aligned') return translate('integrity.recovered')
    if (reason === 'monitoring_ended') return translate('freshness.monitoring_ended')
  }
  if (rule === 'firewall_scan_correlated' && reason === 'monitoring_ended') return translate('scan_correlation.ended')
  if (rule === 'firewall_scan_detected' && reason === 'aligned') return translate('firewall.scan_cleared')
  if (isContainerAlertRule(rule)) {
    if (reason === 'aligned') return translate('container_monitor.alert_aligned')
    if (reason === 'monitoring_ended') return translate('container_monitor.alert_ended')
  }
  const hardware = bareMetalAlertLabels(rule)
  if (hardware) {
    if (reason === 'aligned') return hardware.restored
    if (reason === 'monitoring_ended') return translate('ui.bare_metal_health_monitoring_ended')
    if (reason === 'severity_changed') return translate('ui.bare_metal_health_severity_changed')
  }
  if (rule === 'bucket_public_access_block_incomplete') {
    if (reason === 'aligned') return translate('ui.bucket_public_access_block_restored')
    if (reason === 'monitoring_ended') return translate('ui.bucket_public_access_block_monitoring_ended')
  }
  if (bucketDataProtectionFindings[rule]) {
    if (reason === 'aligned') return translate('ui.bucket_data_protection_aligned')
    if (reason === 'monitoring_ended') return translate('ui.bucket_data_protection_monitoring_ended')
  }
  const cache = rule === 'cache_backup_coverage'
  if (reason === 'aligned') return cache ? translate('ui.cache_protection_restored') : translate('ui.instance_power_aligned')
  if (reason === 'monitoring_ended') return cache ? translate('ui.cache_protection_monitoring_ended') : translate('ui.power_alert_monitoring_ended')
}

export function isContainerAlertRule(rule: string) {
  return rule === 'docker_container_unhealthy' || rule === 'containerd_container_unhealthy' || rule === 'podman_container_unhealthy'
}

export function hostThresholdAlertSource(rule: string, source: string | undefined) {
  if (isHostThresholdAlert(rule) && source) {
    return hostThresholdDefinition(source)?.name
  }
}

export function alertTitle(rule: string, source: string | undefined) {
  if (rule === 'website_traffic_threshold' && source && trafficAlertSources[source]) return trafficAlertSources[source]
  if (rule === podNamespaceThresholdRule) return podThresholdLabel(source)
  return recoveryAlertSource(rule, source) ?? siteProtectionAlertReason(rule, source) ?? siteMalwareAlertLabel(rule, source) ?? hostThresholdAlertSource(rule, source) ?? websiteTLSAlertSource(rule, source) ?? kubernetesAlertSource(rule, source) ?? bareMetalAlertSource(rule, source) ?? alertRules[rule] ?? rule
}

const conditionSources: Readonly<Partial<Record<string, string>>> = {
  memory_pressure: translate('kubernetes.nodes.memory_pressure'),
  disk_pressure: translate('kubernetes.nodes.disk_pressure'),
  pid_pressure: translate('kubernetes.nodes.pid_pressure'),
  network_unavailable: translate('kubernetes.nodes.network_unavailable'),
}

const jobFailureSources: Readonly<Partial<Record<string, string>>> = {
  backoff_limit_exceeded: translate('ui.kubernetes_job_backoff_limit'),
  deadline_exceeded: translate('ui.kubernetes_job_deadline'),
  pod_failure_policy: translate('ui.kubernetes_job_pod_failure_policy'),
}

export function kubernetesAlertSource(rule: string, source: string | undefined) {
  if (rule === 'kubernetes_node_condition' && source) return conditionSources[source]
  if (rule === 'kubernetes_job_failed' && source) return jobFailureSources[source]
}

export const databaseAlertFindings: Readonly<Partial<Record<string, string>>> = {
  database_backup_coverage: 'backup_attention',
  database_restore_coverage: 'recovery_attention',
}

export const bucketAlertFindings: Readonly<Partial<Record<string, string>>> = {
  bucket_encryption_unconfigured: 'encryption_unconfigured',
  bucket_versioning_inactive: 'versioning_inactive',
  bucket_acl_public: 'acl_public',
  bucket_public_access_block_incomplete: 'public_access_block_incomplete',
  ...bucketDataProtectionFindings,
}

export const queueAlertSources: Readonly<Partial<Record<string, string>>> = {
  operation_queue_recovery: translate('ui.to_look_forward_to_taking_over'),
  operation_queue_anomaly: translate('ui.queue_recording_anomaly_for_active_operations'),
}
