import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { sessionSnapshot } from '@/features/session/store'
import { DeliveryPanel } from './delivery/DeliveryPanel'
import { WebsiteMalwarePanel } from './malware/WebsiteMalwarePanel'
import { DiagnosticTimeline, type DiagnosticScope } from './diagnostics/DiagnosticTimeline'
import { FleetPanel } from './FleetPanel'
import { HostHistoryPanel } from './HostHistoryPanel'
import { HostProcessPanel } from './host/HostProcessPanel'
import { HostStoragePanel } from './host/HostStoragePanel'
import { HostServicePanel } from './host/HostServicePanel'
import { WebsiteTrafficPanel } from './traffic/WebsiteTrafficPanel'
import { WebsiteCertificatesPanel } from './certificates/WebsiteCertificatesPanel'
import { WorkspaceFilesPanel } from './files/WorkspaceFilesPanel'
import { dateText } from './format'
import { readSnapshot, type Connector } from './api'
import type { LocalOperation } from './delivery/api'
import { SnapshotResources } from './SnapshotResources'
import { ProtectionStatusPanel } from './protection/ProtectionStatusPanel'
import { MySQLArchiveStatusPanel } from './protection/MySQLArchiveStatusPanel'
import { PostgresWALStatusPanel } from './protection/PostgresWALStatusPanel'
import { MySQLInventoryPanel } from './databases/MySQLInventoryPanel'
import { PostgresInventoryPanel } from './databases/PostgresInventoryPanel'

export const connectorStates: Record<Connector['status'], string> = {
  online: translate('ui.local_online'),
  offline: translate('ui.local_offline'),
  pending: translate('ui.local_pending'),
  revoked: translate('ui.local_revoked'),
}

export function SnapshotPanel({ target, close, certificateSource, trafficSite, operation, openDelivery, openMalware }: {
  target: string; close: () => void; certificateSource?: string; trafficSite?: string; operation?: string; openDelivery: boolean; openMalware: boolean
}) {
  const result = useResourceRead(target, readSnapshot)
  const [deliveries, setDeliveries] = useState(openDelivery || Boolean(operation))
  const [malware, showMalware] = useState(openMalware)
  const [diagnostics, setDiagnostics] = useState(false)
  const [diagnosticScope, setDiagnosticScope] = useState<DiagnosticScope>()
  function openDiagnostics(scope: DiagnosticScope) {
    setDiagnosticScope(scope)
    setDiagnostics(true)
  }
  const [history, setHistory] = useState(false)
  const [processes, showProcesses] = useState(false)
  const [storage, showStorage] = useState(false)
  const [services, showServices] = useState(false)
  const [hostOperation, openHostOperation] = useState<string>()
  function showHostOperation(entry: LocalOperation) {
    openHostOperation(entry.id)
    setDeliveries(true)
  }
  const [traffic, setTraffic] = useState(Boolean(trafficSite))
  const [files, setFiles] = useState(false)
  const [certificates, showCertificates] = useState(Boolean(certificateSource))
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { resources, observed_at, id } = result.data
  const protectionCurrent = result.data.status === 'online' && Boolean(observed_at && Date.now() - Date.parse(observed_at) < 120_000)
  const session = sessionSnapshot()
  const project = session?.project.id
  const openArchive = project ? (id: string) => openDiagnostics({ kind: 'archive', id }) : undefined
  const protectionPanel = <>
    <ProtectionStatusPanel resources={resources} current={protectionCurrent}
      openDiagnostics={project ? (id) => openDiagnostics({ kind: 'protection', id }) : undefined} />
    <MySQLInventoryPanel resources={resources} current={protectionCurrent} connector={target}
      canManage={session?.project.role === 'admin'} saved={showHostOperation} />
    <MySQLArchiveStatusPanel resources={resources} current={protectionCurrent} openDiagnostics={openArchive} />
    <PostgresWALStatusPanel resources={resources} current={protectionCurrent} openDiagnostics={openArchive} />
    <PostgresInventoryPanel resources={resources} current={protectionCurrent} connector={target}
      canManage={session?.project.role === 'admin'} saved={showHostOperation} />
  </>
  const host = resources.find((item) => item.kind === 'linux-host')
  const fleet = resources.find((item) => item.kind === 'k3s-fleet')
  const containerOperations = project ?
    workspaceHref(project, 'container-operations', new URLSearchParams({ connector: id }).toString()) : undefined

  const malwareToggle = <button type="button" aria-expanded={malware}
    onClick={() => showMalware((open) => !open)}>{translate('site_malware.title')}</button>
  const malwarePanel = malware ? <WebsiteMalwarePanel target={target} /> : null
  const certificateToggle = <button type="button" aria-expanded={certificates}
    onClick={() => showCertificates((open) => !open)}>{translate('certificates.title')}</button>
  const certificatePanel = certificates ? <WebsiteCertificatesPanel connector={target} initialSource={certificateSource}
    openDiagnostics={project ? (id) => openDiagnostics({ kind: 'certificate', id }) : undefined} /> : null
  const diagnosticsToggle = project ? <button type="button" aria-expanded={diagnostics} onClick={() => setDiagnostics((open) => !open)}>
    {translate('diagnostics.title')}
  </button> : null
  const diagnosticsPanel = diagnostics && project ?
    <DiagnosticTimeline key={diagnosticScope && JSON.stringify([diagnosticScope.kind, diagnosticScope.id])}
      target={target} project={project} connector={id} scope={diagnosticScope} clearScope={() => setDiagnosticScope(undefined)} /> : null
  const deliveryToggle = <button type="button" aria-expanded={deliveries}
    onClick={() => setDeliveries((open) => !open)}>{translate('delivery.title')}</button>
  const deliveryPanel = deliveries ? <DeliveryPanel key={hostOperation} connector={target}
    observedAt={observed_at} initialOperation={hostOperation ?? operation} /> : null
  const trafficToggle = <button type="button" aria-expanded={traffic} onClick={() => setTraffic((open) => !open)}>{translate('traffic.title')}</button>
  const trafficPanel = traffic ? <WebsiteTrafficPanel connector={target} initialSite={trafficSite}
    openDiagnostics={project ? (site) => openDiagnostics({ kind: 'website', id: site }) : undefined} /> : null
  if (fleet?.fleet) return <section>
    <div className="row-actions">
      <button type="button" onClick={close}>{translate('ui.close_details')}</button>
      {certificateToggle}
      {trafficToggle}
      {malwareToggle}
      {diagnosticsToggle}
      {deliveryToggle}
      {containerOperations ? <a href={containerOperations}>{translate('container_operations.title')}</a> : null}
    </div>
    {certificatePanel}
    {trafficPanel}
    {malwarePanel}
    {diagnosticsPanel}
    {deliveryPanel}
    {protectionPanel}
    <FleetPanel fleet={{ ...fleet, fleet: fleet.fleet }} connected={result.data.status === 'online'}
      members={resources.filter((item) => item.kind === 'k3s-fleet-node' && item.parent === fleet.id)} />
  </section>
  const canReadFiles = session !== undefined && session !== null
  const monitor = project && resources.some((resource) => resource.kind === 'kubernetes-cluster') ?
    workspaceHref(project, 'pod-monitor', new URLSearchParams({ connector: id }).toString()) : undefined
  const docker = project ? workspaceHref(project, 'container-monitor', new URLSearchParams({ connector: id }).toString()) : undefined
  return <section>
    <div className="row-actions">
      <h2>{translate('ui.local_snapshot_heading', id)}</h2>
      {monitor ? <a href={monitor}>{translate('pod.title')}</a> : null}
      {docker ? <a href={docker}>{translate('container_monitor.title')}</a> : null}
      {containerOperations ? <a href={containerOperations}>{translate('container_operations.title')}</a> : null}
      {deliveryToggle}
      {diagnosticsToggle}
      {host ? <button type="button" aria-expanded={history} onClick={() => setHistory((open) => !open)}>{translate('delivery.host_history')}</button> : null}
      {host?.host?.processes && <button type="button" aria-expanded={processes}
        onClick={() => showProcesses((open) => !open)}>{translate('host_process.title')}</button>}
      {host?.host?.storage && <button type="button" aria-expanded={storage}
        onClick={() => showStorage((open) => !open)}>{translate('host_storage.title')}</button>}
      {host?.host?.service_controls?.length ? <button type="button" aria-expanded={services}
        onClick={() => showServices((open) => !open)}>{translate('host_service.title')}</button> : null}
      {trafficToggle}
      {malwareToggle}
      {certificateToggle}
      {canReadFiles ? <button type="button" aria-expanded={files} onClick={() => setFiles((show) => !show)}>{translate('workspace_files.title')}</button> : null}
      <button type="button" onClick={close}>{translate('ui.close_details')}</button>
    </div>
    {history && host ? <HostHistoryPanel connector={target} resource={host}
      openDiagnostics={project && !host.id.includes('/') ? () => openDiagnostics({ kind: 'host', id: host.id, name: host.name }) : undefined} /> : null}
    {processes && host?.host?.processes && <HostProcessPanel key={host.id} target={target} resource={host.id}
      canManage={session?.project.role === 'admin'} saved={showHostOperation} />}
    {storage && host?.host?.storage && <HostStoragePanel key={host.id} target={target} resource={host.id}
      canManage={session?.project.role === 'admin'} saved={showHostOperation} />}
    {services && host && <HostServicePanel key={host.id} target={target} resource={host.id}
      canManage={session?.project.role === 'admin'} saved={showHostOperation} />}
    {certificatePanel}
    {trafficPanel}
    {malwarePanel}
    {files && canReadFiles ? <WorkspaceFilesPanel connector={target} canManage={session?.project.role === 'admin'} /> : null}
    {diagnosticsPanel}
    {deliveryPanel}
    {protectionPanel}
    <p>{translate('ui.operation_backlog_observed_at', dateText(observed_at))}</p>
    <SnapshotResources connector={target} resources={resources.filter((item) => item.kind !== 'protection-schedule' && item.kind !== 'mysql-binlog-archive' && item.kind !== 'postgres-wal-archive' && item.kind !== 'postgres-instance' && item.kind !== 'mysql-instance')} />
  </section>
}
