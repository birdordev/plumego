import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { sessionSnapshot } from '@/features/session/store'
import { DeliveryPanel } from './delivery/DeliveryPanel'
import { FleetPanel } from './FleetPanel'
import { HostHistoryPanel } from './HostHistoryPanel'
import { WebsiteTrafficPanel } from './traffic/WebsiteTrafficPanel'
import { WorkspaceFilesPanel } from './files/WorkspaceFilesPanel'
import { dateText } from './format'
import { readSnapshot, type Connector, type LocalResource } from './api'

export const connectorStates: Record<Connector['status'], string> = {
  online: translate('ui.local_online'),
  offline: translate('ui.local_offline'),
  pending: translate('ui.local_pending'),
  revoked: translate('ui.local_revoked'),
}

const kinds: Record<LocalResource['kind'], string> = {
  'colima-profile': translate('ui.local_colima_profile'),
  'lima-vm': translate('ui.local_lima_vm'),
  'k3s-fleet': translate('fleet.kind'),
  'k3s-fleet-node': translate('fleet.node'),
  'linux-host': translate('ui.local_linux_host'),
  'podman-engine': translate('podman.engine'),
  'podman-image': translate('podman.image'),
  'podman-network': translate('podman.network'),
  'podman-volume': translate('podman.volume'),
  'native-project': translate('delivery.native_project'),
  'docker-engine': translate('ui.local_docker_engine'),
  'compose-project': translate('ui.local_compose_project'),
  'compose-service': translate('ui.local_compose_service'),
  container: translate('ui.local_container'),
  network: translate('ui.local_network'),
  volume: translate('ui.local_volume'),
  'kubernetes-cluster': translate('ui.local_kubernetes_cluster'),
  'kubernetes-namespace': translate('ui.local_kubernetes_namespace'),
  'kubernetes-node': translate('ui.local_kubernetes_node'),
  'kubernetes-workload': translate('ui.local_kubernetes_workload'),
}

const states: Record<LocalResource['state'], string> = {
  running: translate('ui.running'),
  stopped: translate('ui.local_stopped'),
  degraded: translate('ui.local_degraded'),
  unknown: translate('ui.unknown'),
}

const numberFormat = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 1 })

export function SnapshotPanel({ target, close }: { target: string; close: () => void }) {
  const result = useResourceRead(target, readSnapshot)
  const [page, setPage] = useState(0)
  const [deliveries, setDeliveries] = useState(false)
  const [history, setHistory] = useState(false)
  const [traffic, setTraffic] = useState(false)
  const [files, setFiles] = useState(false)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { resources, observed_at, id } = result.data
  const host = resources.find((item) => item.kind === 'linux-host')
  const fleet = resources.find((item) => item.kind === 'k3s-fleet')

  if (fleet?.fleet) return <section>
    <button type="button" onClick={close}>{translate('ui.close_details')}</button>
    <FleetPanel fleet={{ ...fleet, fleet: fleet.fleet }} connected={result.data.status === 'online'}
      members={resources.filter((item) => item.kind === 'k3s-fleet-node' && item.parent === fleet.id)} />
  </section>
  const session = sessionSnapshot()
  const project = session?.project.id
  const canReadFiles = session?.project.role === 'admin'
  const monitor = project && resources.some((resource) => resource.kind === 'kubernetes-cluster') ?
    workspaceHref(project, 'pod-monitor', new URLSearchParams({ connector: id }).toString()) : undefined
  const docker = project ? workspaceHref(project, 'container-monitor', new URLSearchParams({ connector: id }).toString()) : undefined
  const names = new Map(resources.map((item) => [item.id, item.name]))
  const size = 50
  return <section>
    <div className="row-actions">
      <h2>{translate('ui.local_snapshot_heading', id)}</h2>
      {monitor ? <a href={monitor}>{translate('pod.title')}</a> : null}
      {docker ? <a href={docker}>{translate('container_monitor.title')}</a> : null}
      <button type="button" aria-expanded={deliveries} onClick={() => setDeliveries((open) => !open)}>{translate('delivery.title')}</button>
      {host ? <button type="button" aria-expanded={history} onClick={() => setHistory((open) => !open)}>{translate('delivery.host_history')}</button> : null}
      <button type="button" aria-expanded={traffic} onClick={() => setTraffic((open) => !open)}>{translate('traffic.title')}</button>
      {canReadFiles ? <button type="button" aria-expanded={files} onClick={() => setFiles((show) => !show)}>{translate('workspace_files.title')}</button> : null}
      <button type="button" onClick={close}>{translate('ui.close_details')}</button>
    </div>
    {history && host ? <HostHistoryPanel connector={target} resource={host} /> : null}
    {traffic ? <WebsiteTrafficPanel connector={target} /> : null}
    {files && canReadFiles ? <WorkspaceFilesPanel connector={target} /> : null}
    {deliveries ? <DeliveryPanel connector={target} observedAt={observed_at} /> : null}
    <p>{translate('ui.operation_backlog_observed_at', dateText(observed_at))}</p>
    <ConsoleTable columns={[translate('ui.name'), translate('ui.resource_type'), translate('ui.local_parent'), translate('ui.status'), translate('ui.local_configured_capacity'), translate('ui.local_utilization')]}
      rows={resources.slice(page * size, (page + 1) * size).map((item) => ({
        key: item.id,
        cells: [item.name, kinds[item.kind], item.parent && names.get(item.parent), states[item.state], capacity(item), utilization(item)],
      }))} />
    <div className="row-actions">
      {page > 0 ? <button type="button" onClick={() => setPage((value) => value - 1)}>{translate('ui.local_previous_page')}</button> : null}
      {(page + 1) * size < resources.length ? <button type="button" onClick={() => setPage((value) => value + 1)}>{translate('ui.next_page')}</button> : null}
    </div>
  </section>
}

function capacity(resource: LocalResource) {
  if (!resource.cpu && !resource.cpu_milli && !resource.memory_bytes && !resource.disk_bytes) return undefined
  const amount = (value?: number) => value ? numberFormat.format(value / (1024 ** 3)) : translate('ui.unknown')
  const cores = resource.cpu_milli ? numberFormat.format(resource.cpu_milli / 1000) : resource.cpu
  return translate('ui.local_capacity_values', cores ?? translate('ui.unknown'),
    amount(resource.memory_bytes), amount(resource.disk_bytes))
}


function utilization(resource: LocalResource) {
  if (!resource.utilization) return undefined
  const { cpu_milli, memory_bytes, measured_at } = resource.utilization
  return translate('ui.local_utilization_values', numberFormat.format(cpu_milli / 1000),
    numberFormat.format(memory_bytes / (1024 ** 3)), dateText(measured_at))
}
