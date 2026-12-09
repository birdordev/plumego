import { useState } from 'react'
import { TrendPanel, type WindowChoice } from './TrendPanel'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { translate } from '@/shared/i18n/runtime'
import { readPod } from './api'
import { PodEvents } from './PodEvents'
import { DiagnosticLog } from './DiagnosticLog'
import { showPodRelease } from './PodRelease'
import { containerState, podState } from './labels'
import { amount, dateText, memory, milli } from '@/shared/display/monitoring-values'

function amountOrUnknown(value: number | undefined, format: (amount: number) => string) {
  return value === undefined ? translate('ui.unknown') : format(value)
}

export function PodDetails({ path, signal, admin }: { path: string; signal: AbortSignal; admin: boolean }) {
  const [range, setRange] = useState<WindowChoice>('15m')
  const read = useResourceRead(path, readPod, signal)
  if (read.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (read.state === 'error') return <p role="alert">{requestErrorMessage(read.error)}</p>
  const { pod, scope } = read.data
  const release = pod.release_operation
  return <>
    <dl className="detail-list">
      <div><dt>{translate('pod.namespace')}</dt><dd>{scope.namespace}</dd></div>
      <div><dt>{translate('ui.status')}</dt><dd>{podState[pod.state]}</dd></div>
      <div><dt>{translate('pod.uid')}</dt><dd>{pod.uid}</dd></div>
      <div><dt>{translate('pod.node')}</dt><dd>{pod.node ?? translate('ui.unknown')}</dd></div>
      <div><dt>{translate('pod.owner')}</dt><dd>{pod.owner?.name ?? translate('ui.unknown')}</dd></div>
      <div><dt>{translate('pod.created')}</dt><dd>{dateText(pod.created_at)}</dd></div>
      {release ? <div><dt>{translate('pod.release_operation')}</dt><dd><button type="button" className="pod-link"
        onClick={() => showPodRelease(scope.connector, release)}>{release}</button></dd></div> : null}
      {pod.usage ? <div><dt>{translate('pod.metric_at')}</dt><dd>{dateText(pod.usage.sampled_at)}</dd></div> : null}
    </dl>
    <h3>{translate('pod.containers')}</h3>
    <ConsoleTable columns={[translate('ui.name'), translate('ui.status'), translate('pod.restarts'), translate('pod.cpu_allocation'),
      translate('pod.memory_allocation'), translate('pod.previous_exit')]}
      rows={pod.containers.map((item) => ({
        key: item.name, cells: [
          <span>{item.name}{item.init ? <small className="minor">{translate('pod.init')}</small> : null}</span>,
          <span>{containerState[item.state]}{item.reason ? <small className="minor">{item.reason}</small> : null}</span>,
          amount(item.restarts),
          translate('pod.fraction', amountOrUnknown(item.cpu_request_milli, milli), amountOrUnknown(item.cpu_limit_milli, milli)),
          translate('pod.fraction', amountOrUnknown(item.memory_request_bytes, memory), amountOrUnknown(item.memory_limit_bytes, memory)),
          item.last_exit,
        ],
      }))} />
    {scope.history_available ? <TrendPanel path={path.slice(0, path.lastIndexOf('/pods/'))} range={range} onRange={setRange} external uid={pod.uid} /> : null}
    <PodEvents path={path} />
    {admin && scope.log_available ? <DiagnosticLog path={path} signal={signal} containers={pod.containers} /> : null}
  </>
}
