import { useState } from 'react'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { requestErrorMessage } from '@/shared/api/requests'
import { openDetail } from '@/shared/detail/store'
import { translate } from '@/shared/i18n/runtime'
import { readPods } from './api'
import { podReason, podState } from './labels'
import { amount, dateText, memory, milli } from '@/shared/display/monitoring-values'
import { PodDetails } from './PodDetails'
import { useMonitorRead } from '@/shared/api/useMonitorRead'

export function PodList({ path, filter, admin }: { path: string; filter: string; admin: boolean }) {
  return <PodRows key={path + '?' + filter} path={path} filter={filter} admin={admin} />
}

function PodRows({ path, filter, admin }: { path: string; filter: string; admin: boolean }) {
  const [after, setAfter] = useState('')
  const query = new URLSearchParams(filter)
  if (after) query.set('after', after)
  const read = useMonitorRead(path + '/pods?' + query, readPods, 15_000)
  return <section className="pod-panel">
    <header className="pod-panel-heading"><h2>{translate('pod.list')}</h2></header>
    {read?.failed ? <p role="alert">{requestErrorMessage(read.error)}</p> : null}
    {!read ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {read?.data ? <ConsoleTable columns={[translate('ui.name'), translate('ui.status'), translate('pod.node'), translate('pod.restarts'),
      translate('pod.cpu'), translate('pod.memory'), translate('pod.created')]}
      rows={read.data.items.map((pod) => ({
        key: pod.uid, cells: [
          <div><button type="button" className="pod-link" onClick={() => openDetail(pod.name, (_stamp, signal) =>
            <PodDetails path={path + '/pods/' + encodeURIComponent(pod.uid)} signal={signal} admin={admin} />)}>{pod.name}</button>
            {pod.owner ? <small className="minor">{pod.owner.name}</small> : null}</div>,
          <div><span className="pod-status" data-state={pod.state}>{podState[pod.state]}</span>
            {podReason(pod) ? <small className="minor">{podReason(pod)}</small> : null}</div>,
          pod.node, amount(pod.containers.reduce((total, item) => total + item.restarts, 0)),
          pod.usage ? milli(pod.usage.cpu_milli) : undefined, pod.usage ? memory(pod.usage.memory_bytes) : undefined,
          dateText(pod.created_at),
        ],
      }))} /> : null}
    <div className="pod-pagination">
      {after ? <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button> : null}
      {read?.data?.next ? <button type="button" onClick={() => setAfter(read.data?.next ?? '')}>{translate('ui.next_page')}</button> : null}
    </div>
  </section>
}
