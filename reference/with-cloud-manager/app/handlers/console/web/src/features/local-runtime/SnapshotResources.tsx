import { useState } from 'react'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import type { LocalResource } from './api'
import { dateText } from './format'
import { ComposeProjectHistory } from './projects/ComposeProjectHistory'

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
  'protection-schedule': translate('protection_status.title'),
  'mysql-binlog-archive': translate('mysql_archive.title'),
  'postgres-wal-archive': translate('postgres_wal.title'),
  'mysql-instance': translate('mysql_inventory.title'),
  'postgres-instance': translate('postgres_inventory.title'),
  'container-registry': translate('registries.kind'),
  'docker-engine': translate('ui.local_docker_engine'),
  'docker-image': translate('podman.image'),
  'docker-network': translate('ui.local_network'),
  'docker-volume': translate('ui.local_volume'),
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

export function SnapshotResources({ resources, connector }: { resources: LocalResource[]; connector?: string }) {
  const [kind, setKind] = useState('')
  const [state, setState] = useState('')
  const [search, setSearch] = useState('')
  const [page, setPage] = useState(0)
  const [composeProject, selectComposeProject] = useState('')
  const byID = new Map(resources.map((item) => [item.id, item]))
  const selectedProject = resources.find((item) => item.kind === 'compose-project' && item.id === composeProject)
  const services = selectedProject ? new Set(resources.filter((item) =>
    item.kind === 'compose-service' && item.parent === selectedProject.id).map((item) => item.id)) : undefined
  const visible = selectedProject ? resources.filter((item) =>
    item.id === selectedProject.id || item.parent === selectedProject.id || (item.parent && services?.has(item.parent))) : resources
  const availableKinds = [...new Set(visible.map((item) => item.kind))]
    .sort((left, right) => kinds[left].localeCompare(kinds[right], consoleLocale))
  const query = search.trim().toLocaleLowerCase(consoleLocale)
  const matches = visible.filter((item) => {
    if ((kind && item.kind !== kind) || (state && item.state !== state)) return false
    if (!query) return true
    const parentName = item.parent ? byID.get(item.parent)?.name : undefined
    return [item.name, item.id, parentName, item.parent].some((value) => value?.toLocaleLowerCase(consoleLocale).includes(query))
  })
  const size = 50
  const lastPage = Math.max(0, Math.ceil(matches.length / size) - 1)
  const currentPage = Math.min(page, lastPage)

  function clearFilters() {
    setKind('')
    setState('')
    setSearch('')
    setPage(0)
  }

  return <>
    {selectedProject ? <div className="row-actions">
      <h3>{selectedProject.name}</h3>
      <button type="button" onClick={() => { selectComposeProject(''); clearFilters() }}>{translate('ui.close_details')}</button>
    </div> : null}
    <form className="filters" role="search" aria-label={translate('ui.filter_results')}
      onSubmit={(event) => event.preventDefault()}>
      <label>{translate('ui.resource_type')}
        <select value={kind} onChange={(event) => { setKind(event.currentTarget.value); setPage(0) }}>
          <option value="">{translate('ui.all_types')}</option>
          {availableKinds.map((value) => <option key={value} value={value}>{kinds[value]}</option>)}
        </select>
      </label>
      <label>{translate('ui.status')}
        <select value={state} onChange={(event) => { setState(event.currentTarget.value); setPage(0) }}>
          <option value="">{translate('ui.all_status')}</option>
          {Object.entries(states).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
      </label>
      <label>{translate('ui.local_find_resource')}
        <input type="search" name="q" value={search} maxLength={256}
          onChange={(event) => { setSearch(event.currentTarget.value); setPage(0) }} />
      </label>
      <button type="button" onClick={clearFilters} disabled={!kind && !state && !search}>{translate('ui.clear_filters')}</button>
    </form>
    <ConsoleTable columns={[translate('ui.name'), translate('ui.resource_type'), translate('ui.local_parent'), translate('delivery.container_runtime'),
      translate('ui.status'), translate('ui.local_configured_capacity'), translate('ui.local_utilization')]}
      rows={matches.slice(currentPage * size, (currentPage + 1) * size).map((item) => ({
        key: item.id,
        cells: [item.kind === 'compose-project' && !selectedProject ? <button type="button" onClick={() => {
          selectComposeProject(item.id)
          clearFilters()
        }}>{item.name}</button> : item.name, kinds[item.kind], item.parent && (byID.get(item.parent)?.name ?? item.parent),
          resourceRuntime(item, byID),
          states[item.state], capacity(item), utilization(item)],
      }))} />
    <div className="row-actions">
      {currentPage > 0 ? <button type="button" onClick={() => setPage(currentPage - 1)}>{translate('ui.local_previous_page')}</button> : null}
      {currentPage < lastPage ? <button type="button" onClick={() => setPage(currentPage + 1)}>{translate('ui.next_page')}</button> : null}
    </div>
    {connector && selectedProject && selectedProject.compose_engine_sha256 &&
      (selectedProject.runtime === 'docker' || selectedProject.runtime === 'podman') ?
      <ComposeProjectHistory key={selectedProject.id + ':' + selectedProject.compose_engine_sha256} connector={connector}
        project={selectedProject.name} runtime={selectedProject.runtime} engine={selectedProject.compose_engine_sha256} /> : null}
  </>
}

function resourceRuntime(resource: LocalResource, byID: Map<string, LocalResource>) {
  let current: LocalResource | undefined = resource
  for (let depth = 0; current && depth < byID.size; depth++) {
    if (current.runtime) {
      return current.runtime === 'podman' ? 'Podman' : current.runtime === 'docker' ? 'Docker' : current.runtime
    }
    current = current.parent ? byID.get(current.parent) : undefined
  }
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
