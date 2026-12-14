import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { amount, dateText, memory, milli } from '@/shared/display/monitoring-values'
import { translate } from '@/shared/i18n/runtime'
import { readSnapshot } from '../api'
import type { LocalOperation } from '../delivery/api'
import { useHostPlan } from './HostPlanPreview'
import type { HostProcess } from './process-schema'

const sortOptions = {
  cpu: { label: translate('host_process.cpu'), compare: (a: HostProcess, b: HostProcess) => (b.cpu_milli ?? -1) - (a.cpu_milli ?? -1) },
  memory: { label: translate('host_process.memory'), compare: (a: HostProcess, b: HostProcess) => b.rss_bytes - a.rss_bytes },
  pid: { label: 'PID', compare: (a: HostProcess, b: HostProcess) => a.pid - b.pid },
}

const states: Partial<Record<HostProcess['state'], string>> = {
  R: translate('host_process.running'),
  S: translate('host_process.sleeping'),
  D: translate('host_process.waiting'),
  Z: translate('host_process.zombie'),
  T: translate('host_process.stopped'),
  t: translate('host_process.tracing'),
  I: translate('host_process.idle'),
}

export function HostProcessPanel({ target, resource, canManage, saved }: {
  target: string; resource: string; canManage: boolean; saved: (entry: LocalOperation) => void
}) {
  const [search, filter] = useState('')
  const [sort, setSort] = useState<keyof typeof sortOptions>('cpu')
  const result = useMonitorRead(target, readSnapshot, 30_000)
  const snapshot = result?.data
  const host = snapshot?.resources.find((entry) => entry.id === resource && entry.kind === 'linux-host')
  const processes = host?.host?.processes
  const manageable = canManage && snapshot?.status === 'online' && snapshot.observed_at !== undefined &&
    Date.now() - Date.parse(snapshot.observed_at) < 90_000
  const plans = processes?.items.flatMap((item) => item.termination ? [item.termination] : []) ?? []
  const operation = useHostPlan(target, saved, manageable, plans)
  const showActions = manageable && plans.length > 0
  const query = search.trim().toLowerCase()
  const items = (processes?.items ?? []).filter((item) => item.name.toLowerCase().includes(query) ||
    String(item.pid).includes(query)).sort((a, b) => sortOptions[sort].compare(a, b) || a.pid - b.pid)
  return <section aria-label={translate('host_process.title')}>
    <h4>{translate('host_process.title')}</h4>
    {!result && <p role="status">{translate('ui.loading_21bd738e')}</p>}
    {result?.failed && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {host?.utilization && <p>{translate('host.observed_at')} <time dateTime={host.utilization.measured_at}>
      {dateText(host.utilization.measured_at)}</time></p>}
    {snapshot && snapshot.status !== 'online' && <p role="status">{translate('host_process.offline')}</p>}
    {snapshot && (!processes || processes.state === 'unavailable') && <p>{translate('host_process.unavailable')}</p>}
    {processes?.state === 'partial' && <p role="status">{translate('host_process.partial')}</p>}
    {processes?.truncated && <p role="status">{translate('host_process.truncated')}</p>}
    {processes && processes.state !== 'unavailable' && <>
      <div className="row-actions">
        <label>{translate('host_process.filter')} <input type="search" value={search} maxLength={32}
          onChange={(event) => filter(event.target.value)} /></label>
        <label>{translate('host_process.sort')}
          <select value={sort} onChange={(event) => setSort(event.target.value as keyof typeof sortOptions)}>
            {Object.entries(sortOptions).map(([value, entry]) => <option key={value} value={value}>{entry.label}</option>)}
          </select>
        </label>
      </div>
      <ConsoleTable columns={[
        'PID', translate('host_process.name'), translate('ui.status'), translate('host_process.threads'),
        translate('host_process.cpu'), translate('host_process.memory'), ...(showActions ? [translate('ui.actions')] : []),
      ]} rows={items.map((item) => {
        const cells = [item.pid, <bdi>{item.name}</bdi>, states[item.state] ?? item.state, amount(item.threads),
          item.cpu_milli === undefined ? translate('host.sample_missing') : milli(item.cpu_milli), memory(item.rss_bytes)]
        const plan = item.termination
        return { key: item.pid + ':' + item.start_ticks, cells: showActions ? [...cells, plan && <button type="button"
          disabled={operation.pending} onClick={() => operation.choose(plan)}>{translate('host_process.terminate')}</button>] : cells }
      })} />
    </>}
    {operation.preview}
  </section>
}
