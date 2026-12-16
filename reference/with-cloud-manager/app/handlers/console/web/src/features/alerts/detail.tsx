import { translate } from '@/shared/i18n/runtime'
import { requestErrorMessage } from '@/shared/api/requests'
import { DetailFields, type DetailField } from '@/shared/components/DetailFields'
import { StateBadge } from '@/shared/components/RowAction'
import { openDetail } from '@/shared/detail/store'
import { useDetailAction } from '@/shared/detail/useDetailAction'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { recoveryOverdueRule, recoveryAlertRule, recoveryAlertSource, alertRules, bucketAlertFindings, bucketDataProtectionFindings, databaseAlertFindings, isContainerAlertRule, alertResolutionLabel, hostThresholdAlertSource, kubernetesAlertSource, monitorFreshnessLabel, siteProtectionAlertReason, siteProtectionKind, siteMalwareAlertLabel, websiteTLSAlertSource, queueAlertSources } from './labels'
import { isHostThresholdAlert } from './rules/host/labels'
import { podNamespaceThresholdRule, podThresholdLabel } from './rules/pod/labels'
import { containerThresholdAlertRule, containerThresholdGroupLabel } from './rules/container/labels'
import { bareMetalAlertLabels, bareMetalAlertSource } from './bare-metal-labels'
import { kinds } from '@/features/assets/labels'
import { statuses } from '@/shared/display/status-labels'
import { timestamp } from '@/shared/display/time'
import { showOperation } from '@/features/operations/detail/open'
import { showOperationBacklog } from '@/features/operations/backlog/open'
import { request } from '@/features/session/client'
import { projectURL } from '@/features/session/project'
import { sessionSnapshot } from '@/features/session/store'
import { alertsCollection } from './collection'
import { alertDetailSchema } from './schema'
import { workloadSourceLink, workloadSourceRule, workloadSourceStatus } from './workload-source'
import { AlertSilence } from './AlertSilence'
import { ServiceRestartEvidencePanel } from './ServiceRestartEvidencePanel'

function readAlert(target: string, signal: AbortSignal) {
  return request(target, { signal }, alertDetailSchema)
}

export function showAlert(id: string, onReload?: () => void) {
  const target = projectURL() + '/alerts/' + encodeURIComponent(id)
  const admin = sessionSnapshot()?.project.role === 'admin'
  openDetail(translate('ui.alert_details'), (stamp, signal) => <AlertDetail target={target} admin={admin} stamp={stamp} signal={signal}
    onReload={onReload} reload={() => {
    onReload?.()
    showAlert(id, onReload)
  }} />)
}

function AlertDetail({ target, admin, stamp, signal, reload, onReload }:
  { target: string; admin: boolean; stamp: number; signal: AbortSignal; reload: () => void; onReload?: () => void }) {
  const result = useResourceRead(target, readAlert, signal)
  const { busy, run } = useDetailAction(stamp)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>

  const alert = result.data
  const finding = bucketAlertFindings[alert.rule]
  const databaseFinding = databaseAlertFindings[alert.rule]
  const queueSource = queueAlertSources[alert.rule]
  const isTagAlert = alert.rule === 'tag_noncompliant'
  const isCacheAlert = alert.rule === 'cache_backup_coverage'
  const isPowerAlert = alert.rule === 'instance_power_drift'
  const isBareMetalAlert = Boolean(bareMetalAlertLabels(alert.rule))
  const isNodeAlert = alert.rule === 'kubernetes_node_not_ready' || alert.rule === 'kubernetes_node_condition'
  const isWorkloadAlert = alert.rule === 'kubernetes_deployment_rollout_deadline' || alert.rule === 'kubernetes_job_failed'
  const isPodAlert = alert.rule === 'kubernetes_pod_unhealthy'
  const isNamespaceThreshold = alert.rule === podNamespaceThresholdRule
  const isContainerAlert = isContainerAlertRule(alert.rule)
  const isContainerThreshold = alert.rule === containerThresholdAlertRule
  const siteProtection = siteProtectionKind(alert.rule)
  const isTrafficSourceAlert = alert.rule === 'website_traffic_source_unhealthy'
  const isCertificateAlert = alert.rule === 'website_tls_health'
  const project = sessionSnapshot()?.project.id
  const [cluster, namespace, uid] = isPodAlert || isNamespaceThreshold ? alert.subject_id.split('/') : []
  const affectedPod = project && cluster && namespace && uid
    ? workspaceHref(project, 'pod-monitor', new URLSearchParams({ cluster, namespace, uid }).toString())
    : undefined
  const affectedNamespace = project && isNamespaceThreshold && cluster && namespace
    ? workspaceHref(project, 'pod-monitor', new URLSearchParams({
      cluster, namespace, state: alert.source_status === 'pending' ? 'pending' : 'unhealthy',
    }).toString())
    : undefined
  const [connector, engine, containerID] = isContainerAlert || isContainerThreshold ? alert.subject_id.split('/') : []
  const affectedContainerGroup = project && isContainerThreshold && connector && engine && containerID
    ? workspaceHref(project, 'container-monitor', new URLSearchParams({ connector, engine, state: 'unhealthy',
      ...(containerID === '_all' ? {} : { compose_project: containerID }),
    }).toString()) : undefined
  const affectedContainer = project && isContainerAlert && connector && engine && containerID
    ? workspaceHref(project, 'container-monitor', new URLSearchParams({ connector, engine, uid: containerID }).toString())
    : undefined
  const [certificateConnector, certificateSource] = isCertificateAlert ? alert.subject_id.split('/') : []
  const affectedCertificate = project && certificateConnector && certificateSource
    ? workspaceHref(project, 'local-runtime', new URLSearchParams({ connector: certificateConnector, certificate_source: certificateSource }).toString())
    : undefined
  const freshness = monitorFreshnessLabel(alert.rule)
  const workloadSource = workloadSourceRule(alert.rule)
  const affectedWorkloadSource = workloadSource && project ? workloadSourceLink(project, alert.rule, alert.subject_id) : undefined
  const scanEvidence = alert.rule === 'firewall_scan_correlated' && project
    ? workspaceHref(project, 'local-runtime', new URLSearchParams({ scan_incident: alert.subject_id }).toString()) : undefined
  const siteMalware = siteMalwareAlertLabel(alert.rule, alert.source_status)
  const malwareEvidence = siteMalware && project
    ? workspaceHref(project, 'local-runtime', new URLSearchParams({ connector: alert.subject_id.split('/')[0], malware: '1' }).toString()) : undefined
  const hostThreshold = isHostThresholdAlert(alert.rule)
  const hostConnector = hostThreshold ? alert.subject_id.split('/')[0] : undefined
  const affectedConnector = (freshness || hostConnector) && project
    ? workspaceHref(project, 'local-runtime', new URLSearchParams({ connector: hostConnector ?? alert.subject_id }).toString())
    : undefined
  const [backupConnector, backupSchedule] = siteProtection ? alert.subject_id.split('/') : []
  const affectedBackup = project && backupConnector && backupSchedule
    ? workspaceHref(project, 'local-runtime', new URLSearchParams({ connector: backupConnector }).toString())
    : undefined
  const [trafficConnector, trafficSite] = isTrafficSourceAlert ? alert.subject_id.split('/') : []
  const affectedTrafficSite = project && trafficConnector && trafficSite
    ? workspaceHref(project, 'local-runtime', new URLSearchParams({ connector: trafficConnector, traffic_site: trafficSite }).toString())
    : undefined
  const trafficSourceStatus = isTrafficSourceAlert ? (alert.source_status === 'unavailable'
    ? translate('website_health.unavailable') : translate('website_health.stale')) : undefined
  const bucketReport = finding && project
    ? workspaceHref(project, 'bucket-protection', new URLSearchParams({ account: alert.account, finding }).toString())
    : undefined
  const tagReport = isTagAlert && project ? workspaceHref(project, 'tag-compliance') : undefined
  const affectedAsset = (isPowerAlert || isBareMetalAlert || isNodeAlert || isWorkloadAlert) && alert.asset_id && project ? workspaceHref(project, 'assets', new URLSearchParams({
    account: alert.account, region: alert.region ?? '', kind: alert.resource_kind, q: alert.asset_id,
  }).toString()) : undefined
  const databaseReport = databaseFinding && project ? workspaceHref(project, 'database-protection', new URLSearchParams({
    account: alert.account, region: alert.region ?? '', finding: databaseFinding,
  }).toString()) : undefined
  const cacheReport = isCacheAlert && project ? workspaceHref(project, 'cache-protection', new URLSearchParams({
    account: alert.account, region: alert.region ?? '', finding: 'backup_attention',
  }).toString()) : undefined
  const cacheAsset = isCacheAlert && project && alert.asset_id ? workspaceHref(project, 'assets', new URLSearchParams({
    account: alert.account, region: alert.region ?? '', kind: 'cache-instance', q: alert.asset_id,
  }).toString()) : undefined
  const queueOperations = queueSource && project ? workspaceHref(project, 'operations', new URLSearchParams({
    account: alert.account,
    queue_issue: alert.rule === 'operation_queue_anomaly' ? 'anomaly' : 'overdue_recovery',
  }).toString()) : undefined
  const protectionSource = (databaseFinding || isCacheAlert) ? (alert.source_status === 'outdated' ? translate('ui.it_s_old_evidence') : translate('ui.no_evidence_available')) : undefined
  const powerSource = isPowerAlert ? translate('ui.instance_power_drifted') : undefined
  const bucketSource = finding === 'acl_public' || finding === 'public_access_block_incomplete' || bucketDataProtectionFindings[alert.rule]
    ? alertRules[alert.rule] : undefined
  const closeReason = alertResolutionLabel(alert.rule, alert.resolution_reason)
  const kubernetesSource = (isNodeAlert || isWorkloadAlert || isPodAlert) ? kubernetesAlertSource(alert.rule, alert.source_status) ?? alertRules[alert.rule] : undefined
  const recovery = alert.rule === recoveryAlertRule || alert.rule === recoveryOverdueRule
  const [recoveryConnector, recoveryKind, recoveryTarget] = alert.subject_id.split('/')
  const recoveryReport = recovery && project ? workspaceHref(project, 'recovery-ledger',
    new URLSearchParams({ connector: recoveryConnector, kind: recoveryKind, target: recoveryTarget,
      ...(alert.rule === recoveryOverdueRule && !alert.resolved_at ? { outcome: 'overdue' } : {}) }).toString()) : undefined
  const sourceStatus = recoveryAlertSource(alert.rule, alert.source_status) ?? siteProtectionAlertReason(alert.rule, alert.source_status) ?? siteMalware ?? (isNamespaceThreshold ? podThresholdLabel(alert.source_status) : undefined) ?? (alert.rule === 'firewall_scan_correlated' ? alertRules[alert.rule] : undefined) ?? trafficSourceStatus ?? workloadSourceStatus(alert.rule, alert.source_status) ?? freshness ?? queueSource ?? protectionSource ?? powerSource ?? kubernetesSource ?? (isContainerAlert ? alertRules[alert.rule] : undefined) ??
    hostThresholdAlertSource(alert.rule, alert.source_status) ?? websiteTLSAlertSource(alert.rule, alert.source_status) ?? bareMetalAlertSource(alert.rule, alert.source_status) ?? bucketSource ?? (finding === 'encryption_unconfigured' ? translate('ui.unconfigured')
    : finding === 'versioning_inactive' ? translate('ui.disabled_f95ea7f4') : isTagAlert ? translate('ui.unsatisfactory_rule') : statuses[alert.source_status] || alert.source_status)
  const scope = alert.budget_scope
  const projectBudgetScope = alert.resource_kind === 'billing-project-budget' || alert.resource_kind === 'billing-cost-center-budget'
  const budgetLink = admin && project && scope?.center ? workspaceHref(project, 'project-budget', new URLSearchParams({
    period: scope.period, source: scope.source, currency: scope.currency, basis: scope.basis, center: scope.center,
  }).toString()) : undefined
  const fields: DetailField[] = [[translate('ui.rule'), alertRules[alert.rule] || alert.rule], [translate('ui.status'), <StateBadge status={alert.status} label={closeReason} />],
    [translate('ui.trigger_time'), timestamp(alert.opened_at)], [translate('ui.trigger_status'), sourceStatus],
    recovery ? [translate('pod.connector'), recoveryConnector] : siteProtection ? [translate('pod.connector'), backupConnector] : isTrafficSourceAlert ? [translate('pod.connector'), trafficConnector] : workloadSource ? [translate('pod.connector'), alert.subject_id.split('/')[0]] : freshness || hostConnector ? [translate('pod.connector'), hostConnector ?? alert.subject_id] : isCertificateAlert ? [translate('pod.connector'), certificateConnector] : isContainerAlert || isContainerThreshold ? [translate('pod.connector'), connector] : isTagAlert ? [translate('ui.scope_of_inspection'), translate('ui.project_owned_assets')] : [translate('ui.cloud_account'), projectBudgetScope ? translate('ui.project_selected_account') : alert.account],
    [translate('ui.region'), queueSource ? translate('ui.total_territory') : alert.region || translate('ui.global')], [translate('ui.resource_type'), recovery ? translate('recovery_ledger.operation') : queueSource ? translate('ui.operation_queue') : isCertificateAlert ? translate('certificates.title') : isTrafficSourceAlert ? translate('traffic.title') : siteProtection ? siteProtection : freshness ? translate('pod.connector') : workloadSource ? translate('workload_source.kind') : kinds[alert.resource_kind] || alert.resource_kind],
    isCertificateAlert ? [translate('certificates.source'), certificateSource] : finding ? [translate('ui.scope_of_inspection'), translate('ui.the_bin_belongs_to_this_project_under_the_cloud_account')] : isTagAlert ? [translate('ui.label_rule_version'), alert.subject_id.split('/')[0]]
      : queueSource ? [translate('ui.scope_of_inspection'), translate('ui.project_operations_under_the_cloud_account')]
      : databaseFinding ? [translate('ui.instances_of_databases'), alert.subject_id.split('/').at(-1) ?? alert.subject_id] : [translate('ui.object_id'), alert.asset_id || alert.subject_id]]
  if (isContainerThreshold && containerID) fields.push([translate('container_threshold.group'), containerThresholdGroupLabel(containerID)])
  fields.push([translate('alert_delivery.alert_ref'), <code>{alert.id.slice(-6)}</code>])
  if (isCertificateAlert && alert.subject_id.split('/')[2]) fields.push([translate('certificates.domain'), alert.subject_id.split('/')[2]])
  if (scope) fields.push(
    [translate('ui.term'), scope.period], [translate('ui.original_currency'), scope.currency], [translate('ui.source'), scope.source === 'native' ? translate('ui.vendor_s_bills') : 'FOCUS 1.0'],
    [translate('ui.cost_calibration'), scope.basis === 'billed' ? translate('ui.bill_amount') : translate('ui.amortized_costs')],
  )
  if (scope?.center) fields.push([translate('ui.cost_centre'), scope.center])
  if (alert.node_uid) fields.push([translate('ui.kubernetes_alert_node_uid'), alert.node_uid])
  if (alert.workload_uid) fields.push([translate('ui.kubernetes_alert_workload_uid'), alert.workload_uid])
  if (alert.acknowledged_at) fields.push([translate('ui.confirmed_8a89ba32'), alert.acknowledged_by || '—'], [translate('ui.time_confirmed'), timestamp(alert.acknowledged_at)])
  const hasCloseReason = recovery || Boolean(scanEvidence) || siteProtection || isTrafficSourceAlert || Boolean(freshness || workloadSource) || hostThreshold || isPowerAlert || isBareMetalAlert || isNodeAlert || isWorkloadAlert || isPodAlert || isNamespaceThreshold || isContainerAlert || isContainerThreshold || isCacheAlert ||
    finding === 'public_access_block_incomplete' || bucketDataProtectionFindings[alert.rule]
  if (alert.resolved_at) fields.push([hasCloseReason ? translate('ui.power_alert_closed_at') : translate('ui.recovery_time'), timestamp(alert.resolved_at)])

  function acknowledge() {
    void run(() => request(target + '/acknowledgement', { method: 'POST', match: alert.revision }),
      () => { void alertsCollection.refresh(); reload() })
  }

  return <>
    <DetailFields fields={fields} />
    {alert.service_restart_evidence && <ServiceRestartEvidencePanel evidence={alert.service_restart_evidence} subject={alert.subject_id} project={project} />}
    {admin ? <AlertSilence until={alert.silenced_until} resolved={alert.status === 'resolved'} busy={busy}
      update={(seconds) => { void run(() => request(target + '/notification-silence', {
        method: 'PUT', match: alert.revision, body: JSON.stringify({ seconds }),
      }), reload) }} /> : null}
    <div className="row-actions">
      {queueSource ? <button type="button" onClick={() => showOperationBacklog(projectURL(), new URLSearchParams({ account: alert.account }).toString())}>{translate('ui.check_account_backlog')}</button>
        : alert.rule.startsWith('operation_') ? <button type="button" onClick={() => showOperation(alert.subject_id, onReload)}>{translate('ui.view_association_operations')}</button> : null}
      {queueOperations ? <a href={queueOperations}>{translate('ui.view_affected_operations')}</a> : null}
      {budgetLink ? <a href={budgetLink}>{translate('ui.project_budget_view_cost_center_budget')}</a> : null}
      {recoveryReport ? <a href={recoveryReport}>{translate('recovery_ledger.title')}</a> : null}
      {bucketReport ? <a href={bucketReport}>{translate('ui.check_the_barrel_protection_report')}</a> : null}
      {databaseReport ? <a href={databaseReport}>{translate('ui.view_database_restoration_security')}</a> : null}
      {cacheReport ? <a href={cacheReport}>{translate('ui.cache_protection_title')}</a> : null}
      {cacheAsset ? <a href={cacheAsset}>{translate('ui.view_resource_list')}</a> : null}
      {tagReport ? <a href={tagReport}>{translate('ui.view_current_label_compliance')}</a> : null}
      {affectedAsset ? <a href={affectedAsset}>{translate('ui.view_resource_list')}</a> : null}
      {affectedPod ? <a href={affectedPod}>{translate('pod.title')}</a> : null}
      {affectedNamespace ? <a href={affectedNamespace}>{translate('pod.title')}</a> : null}
      {affectedContainer ? <a href={affectedContainer}>{translate('container_monitor.title')}</a> : null}
      {affectedContainerGroup ? <a href={affectedContainerGroup}>{translate('container_monitor.title')}</a> : null}
      {affectedWorkloadSource ? <a href={affectedWorkloadSource.href}>{affectedWorkloadSource.title}</a> : null}
      {scanEvidence ? <a href={scanEvidence}>{translate('scan_correlation.title')}</a> : null}
      {malwareEvidence ? <a href={malwareEvidence}>{translate('site_malware.title')}</a> : null}
      {affectedConnector ? <a href={affectedConnector}>{translate('freshness.open_connector')}</a> : null}
      {affectedBackup ? <a href={affectedBackup}>{siteProtection}</a> : null}
      {affectedTrafficSite ? <a href={affectedTrafficSite}>{translate('traffic.title')}</a> : null}
      {affectedCertificate ? <a href={affectedCertificate}>{translate('certificates.title')}</a> : null}
      {alert.status === 'open' && admin ? <button type="button" disabled={busy} onClick={acknowledge}>{translate('ui.acknowledge_alert')}</button> : null}
    </div>
  </>
}
