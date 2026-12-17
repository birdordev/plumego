import { translate } from '@/shared/i18n/runtime'
import { mysqlArchiveStates, postgresWALStates } from '../protection/archive-states'
import { protectionStatuses } from '../protection/statuses'
import { tlsStates } from '../certificates/labels'
import { fleetLayers, fleetStates } from '../FleetTimeline'
import { operationKindLabel, operationStatuses } from '../delivery/labels'
import type { DiagnosticEvent, DiagnosticSource } from './api'

export const diagnosticSources: Record<DiagnosticSource, string> = {
  archive: translate('diagnostics.archive'),
  protection: translate('protection_status.title'),
  connector: translate('diagnostics.connector'),
  host: translate('diagnostics.host'),
  fleet: translate('diagnostics.fleet'),
  container: translate('diagnostics.container'),
  pod: translate('diagnostics.pod'),
  certificate: translate('certificates.title'),
  website: translate('traffic.title'),
  operation: translate('ui.operation'),
  alert: translate('diagnostics.alert'),
}

export const connectionStatuses = {
  online: translate('ui.local_online'),
  offline: translate('ui.local_offline'),
  pending: translate('ui.local_pending'),
  revoked: translate('ui.local_revoked'),
}

const codes: Record<string, string> = {
  archive_status: translate('diagnostics.archive_status'),
  archive_older_sample: translate('diagnostics.archive_older_sample'),
  archive_removed: translate('diagnostics.archive_removed'),
  schedule_status: translate('diagnostics.schedule_status'),
  schedule_removed: translate('diagnostics.schedule_removed'),
  repository_check: translate('diagnostics.repository_check'),
  audit_removed: translate('diagnostics.audit_removed'),
  certificate_observed: translate('diagnostics.certificate_observed'),
  certificate_changed: translate('certificates.changed'),
  certificate_unavailable: translate('certificates.monitor_unavailable'),
  certificate_empty: translate('certificates.empty_sites'),
  registered: translate('diagnostics.registered'),
  revoked: translate('ui.local_revoked'),
  connected: translate('diagnostics.connected'),
  offline: translate('ui.local_offline'),
  recovered: translate('diagnostics.recovered'),
  service_observed: translate('diagnostics.service_observed'),
  service_state_changed: translate('diagnostics.service_changed'),
  service_unobserved: translate('diagnostics.service_unobserved'),
  fleet_state_changed: translate('diagnostics.fleet_changed'),
  fleet_identity_changed: translate('diagnostics.fleet_replaced'),
  website_log_observed: translate('diagnostics.website_log_observed'),
  website_log_unavailable: translate('diagnostics.website_log_unavailable'),
  website_log_recovered: translate('website_health.recovered'),
  discovered: translate('container_monitor.event_discovered'),
  removed: translate('container_monitor.event_removed'),
  state_changed: translate('container_monitor.event_state'),
  health_changed: translate('container_monitor.event_health'),
  restarted: translate('container_monitor.event_restart'),
  oom_killed: translate('container_monitor.event_oom'),
  opened: translate('diagnostics.alert_opened'),
  acknowledged: translate('diagnostics.alert_acknowledged'),
  resolved: translate('diagnostics.alert_resolved'),
  write_authorized: translate('diagnostics.operation_authorized'),
  abandoned: translate('diagnostics.operation_abandoned'),
}

const alertRules: Record<string, string> = {
  local_mysql_binlog_archive_unhealthy: translate('mysql_archive.alert'),
  local_protection_schedule_unhealthy: translate('protection_status.alert'),
  local_repository_unhealthy: translate('protection_status.repository_alert'),
  local_recovery_overdue: translate('recovery_ledger.overdue'),
  local_recovery_objectives_unhealthy: translate('recovery_ledger.alert'),
  local_postgres_wal_archive_unhealthy: translate('postgres_wal.alert'),
  docker_container_unhealthy: translate('diagnostics.container_unhealthy'),
  podman_container_unhealthy: translate('diagnostics.container_unhealthy'),
  containerd_container_unhealthy: translate('diagnostics.container_unhealthy'),
  kubernetes_pod_unhealthy: translate('diagnostics.pod_unhealthy'),
  site_malware_detected: translate('site_malware.detected'),
  site_malware_unverified: translate('site_malware.unverified'),
  firewall_scan_detected: translate('diagnostics.firewall_scan'),
  website_traffic_threshold: translate('diagnostics.traffic_threshold'),
  website_traffic_source_unhealthy: translate('website_health.alert'),
  website_tls_health: translate('diagnostics.tls_health'),
}

function label(labels: Readonly<Record<string, string | undefined>>, key: string) {
  return Object.hasOwn(labels, key) ? labels[key] ?? key : key
}

export function diagnosticCode(event: DiagnosticEvent) {
  if (event.source === 'pod') return event.code
  if (event.source === 'operation' && Object.hasOwn(operationStatuses, event.code)) return label(operationStatuses, event.code)
  return label(codes, event.code)
}

export function diagnosticContext(event: DiagnosticEvent) {
  switch (event.source) {
    case 'archive': return event.context === 'mysql-binlog-archive' ? translate('mysql_archive.title') : translate('postgres_wal.title')
    case 'operation': return operationKindLabel(event.context)
    case 'alert': return label(alertRules, event.context)
    case 'fleet': return label(fleetLayers, event.context)
    default: return event.context
  }
}

export function diagnosticState(event: DiagnosticEvent) {
  if (event.source === 'archive' || (event.source === 'alert' && event.code === 'opened')) {
    switch (event.context) {
      case 'mysql-binlog-archive':
      case 'local_mysql_binlog_archive_unhealthy': return label(mysqlArchiveStates, event.state)
      case 'postgres-wal-archive':
      case 'local_postgres_wal_archive_unhealthy': return label(postgresWALStates, event.state)
    }
  }
  if (event.source === 'protection') {
    if (event.state === 'failed') return translate('protection_status.audit_failed')
    return label(protectionStatuses, event.state)
  }
  if (event.source === 'connector') return label(connectionStatuses, event.state)
  if (event.source === 'fleet' || event.source === 'host') return label(fleetStates, event.state)
  if (event.source === 'certificate') return label(tlsStates, event.state)
  if (event.source === 'website') return label(websiteLogStates, event.state)
  if (event.state === 'Warning') return translate('diagnostics.warning')
  if (event.state === 'Normal') return translate('diagnostics.normal')
  if (event.state === 'monitoring_ended') return translate('diagnostics.monitoring_ended')
  if (event.source === 'alert' && event.context === 'local_recovery_overdue' && event.state === 'aligned') {
    return translate('recovery_ledger.overdue_closed')
  }
  if (event.state === 'aligned') return translate('diagnostics.aligned')
  return event.state
}

const websiteLogStates = {
  current: translate('website_health.current'),
  unavailable: translate('website_health.unavailable'),
}
