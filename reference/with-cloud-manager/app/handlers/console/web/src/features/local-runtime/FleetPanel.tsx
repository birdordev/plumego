import { useState } from 'react'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { sessionSnapshot } from '@/features/session/store'
import type { LocalResource } from './api'
import { dateText } from './format'
import { FleetTimeline, stateLabel } from './FleetTimeline'
import type { FleetSample } from './fleet-schema'

const number = new Intl.NumberFormat(consoleLocale, { maximumFractionDigits: 1 })
const base = 1024

export function FleetPanel({ fleet, members, connected }: {
  fleet: LocalResource & { fleet: FleetSample }, members: LocalResource[], connected: boolean
}) {
  const [rack, setRack] = useState('')
  const racks = Array.from(new Set(members.flatMap((member) => member.fleet?.rack ? [member.fleet.rack] : []))).sort()
  const selected = members.flatMap((m) => m.fleet && (!rack || rack === m.fleet.rack) ? [{ ...m, fleet: m.fleet }] : [])
  const podConnector = fleet.fleet.pod_connector
  const project = sessionSnapshot()?.project.id
  const stale = !connected || Date.now() - Date.parse(fleet.fleet.observed_at) > 180_000
  const ready = members.filter((member) => member.fleet?.node === 'ready' || member.fleet?.node === 'cordoned').length
  const etcd = members.filter((member) => member.fleet?.etcd).length
  return <section>
    <div className="row-actions">
      <h2>{translate('fleet.title', fleet.name)}</h2>
      {project && podConnector ? <a href={workspaceHref(project, 'pod-monitor', new URLSearchParams({ connector: podConnector }).toString())}>{translate('pod.title')}</a> : null}
      {project ? <a href={workspaceHref(project, 'alerts')}>{translate('ui.project_alerts')}</a> : null}
      {project ? <a href={workspaceHref(project, 'operations')}>{translate('fleet.operations')}</a> : null}
    </div>
    <p>{translate('fleet.summary', ready, members.length, etcd,
      stateLabel(fleet.fleet.api_ready ? 'ready' : 'not_ready'), dateText(fleet.fleet.observed_at))}</p>
    {stale ? <p role="status">{translate('fleet.stale')}</p> : null}
    {racks.length > 0 ? <label>{translate('fleet.rack')}
      <select value={rack} onChange={(event) => setRack(event.target.value)}>
        <option value="">{translate('fleet.all_racks')}</option>
        {racks.map((rackName) => <option key={rackName}>{rackName}</option>)}
      </select>
    </label> : null}
    <ConsoleTable columns={[
      translate('ui.name'), translate('fleet.rack'), translate('fleet.power'), translate('fleet.hardware'),
      translate('fleet.host'), translate('fleet.service'), translate('fleet.node'), translate('fleet.etcd'),
      translate('fleet.allocatable'), translate('fleet.diagnostics'),
    ]} rows={selected.map((member) => {
      const n = member.fleet
      const bmc = project && n.system_uuid ? workspaceHref(project, 'assets',
        new URLSearchParams({ kind: 'bare-metal', q: n.system_uuid }).toString()) : undefined
      return {
        key: member.id,
        cells: [
          <>{member.name}{n.node_uid ? <span className="minor">{n.node_uid}</span> : null}</>, n.rack,
          <>{stateLabel(n.power)} {bmc ? <a href={bmc}>{translate('fleet.bmc_asset')}</a> : null}</>,
          stateLabel(n.hardware), stateLabel(n.host), stateLabel(n.service), stateLabel(n.node),
          n.role === 'server' ? stateLabel(n.etcd === undefined ? 'unknown' : n.etcd ? 'ready' : 'not_ready') : undefined,
          member.cpu_milli !== undefined || member.memory_bytes !== undefined ?
            translate('fleet.resources', number.format((member.cpu_milli ?? 0) / 1000),
              number.format((member.memory_bytes ?? 0) / base ** 3)) : undefined,
          <Diagnostics sample={n} />,
        ],
      }
    })} />
    <FleetTimeline items={[fleet, ...selected].map((item) => ({ name: item.name, sample: item.fleet }))} />
  </section>
}

function Diagnostics({ sample }: { sample: FleetSample }) {
  const m = sample.metrics
  if (!m) return null
  const disk = m.disk_available_kib === undefined ? undefined : number.format(m.disk_available_kib / base ** 2)
  const drops = m.network_receive_drops_total === undefined || m.network_transmit_drops_total === undefined ?
    undefined : number.format(m.network_receive_drops_total + m.network_transmit_drops_total)
  const tls = m.tls_warning_recent
  const io = m.disk_io_milliseconds_total
  const cpu = m.host_cpu_busy_permille
  const memory = m.memory_total_kib !== undefined && m.memory_available_kib !== undefined && m.memory_total_kib >= m.memory_available_kib ?
    number.format((m.memory_total_kib - m.memory_available_kib) / base ** 2) : undefined
  return <dl>
    {cpu !== undefined ? <><dt>{translate('fleet.cpu_busy')}</dt><dd>{translate('fleet.percent', number.format(cpu / 10))}</dd></> : null}
    {memory !== undefined ? <><dt>{translate('fleet.memory_used')}</dt><dd>{translate('fleet.gib', memory)}</dd></> : null}
    {disk !== undefined ? <><dt>{translate('fleet.disk_free')}</dt><dd>{translate('fleet.gib', disk)}</dd></> : null}
    {drops !== undefined ? <><dt>{translate('fleet.network_drops')}</dt><dd>{drops}</dd></> : null}
    {io !== undefined ? <><dt>{translate('fleet.disk_io')}</dt><dd>{translate('fleet.seconds', number.format(io / 1000))}</dd></> : null}
    {tls !== undefined ? <><dt>{translate('fleet.tls_warnings')}</dt><dd>{number.format(tls)}</dd></> : null}
    {m.etcd_wal_fsync_average_microseconds !== undefined ?
      <><dt>{translate('fleet.etcd_fsync')}</dt><dd>{translate('fleet.milliseconds', number.format(m.etcd_wal_fsync_average_microseconds / 1000))}</dd></> : null}
  </dl>
}
