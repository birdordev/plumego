import { translate } from '../../shared/i18n/runtime'
export const alertRules: Readonly<Partial<Record<string, string>>> = {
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
  database_backup_coverage: translate('ui.insufficient_database_backup_security'),
  cache_backup_coverage: translate('ui.cache_protection_alert'),
  database_restore_coverage: translate('ui.database_restoration_window_is_not_secure_enough'),
  tag_noncompliant: translate('ui.missing_required_tags'),
  instance_power_drift: translate('ui.project_instance_power_drift'),
  bare_metal_health: translate('ui.bare_metal_health_alert'),
  bare_metal_storage_health: translate('ui.bare_metal_storage_health_alert'),
  kubernetes_node_not_ready: translate('ui.kubernetes_node_not_ready'),
  kubernetes_node_condition: translate('ui.kubernetes_node_condition'),
  billing_budget_warning: translate('ui.budget_early_warning'),
  billing_budget_exceeded: translate('ui.reached_budget_level'),
}

export function alertResolutionLabel(rule: string, reason: string | undefined) {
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
  if (rule === 'bare_metal_health' || rule === 'bare_metal_storage_health') {
    if (reason === 'aligned') return rule === 'bare_metal_storage_health'
      ? translate('ui.bare_metal_storage_health_restored') : translate('ui.bare_metal_health_restored')
    if (reason === 'monitoring_ended') return translate('ui.bare_metal_health_monitoring_ended')
    if (reason === 'severity_changed') return translate('ui.bare_metal_health_severity_changed')
  }
  if (rule === 'bucket_public_access_block_incomplete') {
    if (reason === 'aligned') return translate('ui.bucket_public_access_block_restored')
    if (reason === 'monitoring_ended') return translate('ui.bucket_public_access_block_monitoring_ended')
  }
  const cache = rule === 'cache_backup_coverage'
  if (reason === 'aligned') return cache ? translate('ui.cache_protection_restored') : translate('ui.instance_power_aligned')
  if (reason === 'monitoring_ended') return cache ? translate('ui.cache_protection_monitoring_ended') : translate('ui.power_alert_monitoring_ended')
}

export function bareMetalAlertSource(rule: string, source: string | undefined) {
  if (rule === 'bare_metal_storage_health') {
    if (source === 'warning') return translate('ui.bare_metal_storage_health_warning')
    if (source === 'critical') return translate('ui.bare_metal_storage_health_critical')
  }
  if (rule !== 'bare_metal_health') return
  if (source === 'warning') return translate('ui.bare_metal_health_warning')
  if (source === 'critical') return translate('ui.bare_metal_health_critical')
}

export function alertTitle(rule: string, source: string | undefined) {
  return nodeConditionAlertSource(rule, source) ?? bareMetalAlertSource(rule, source) ?? alertRules[rule] ?? rule
}

const conditionSources: Readonly<Partial<Record<string, string>>> = {
  memory_pressure: translate('kubernetes.nodes.memory_pressure'),
  disk_pressure: translate('kubernetes.nodes.disk_pressure'),
  pid_pressure: translate('kubernetes.nodes.pid_pressure'),
  network_unavailable: translate('kubernetes.nodes.network_unavailable'),
}

export function nodeConditionAlertSource(rule: string, source: string | undefined) {
  if (rule === 'kubernetes_node_condition' && source) return conditionSources[source]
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
}

export const queueAlertSources: Readonly<Partial<Record<string, string>>> = {
  operation_queue_recovery: translate('ui.to_look_forward_to_taking_over'),
  operation_queue_anomaly: translate('ui.queue_recording_anomaly_for_active_operations'),
}
