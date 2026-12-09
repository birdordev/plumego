import { useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { DetailFields } from '@/shared/components/DetailFields'
import { amount, dateText } from '@/shared/display/monitoring-values'
import { openDetail } from '@/shared/detail/store'
import { translate } from '@/shared/i18n/runtime'
import { readRuntimeContainer, readContainerEvents } from './api'
import { ContainerDiagnostics } from './ContainerDiagnostics'
import { ContainerTrend, type ContainerWindow } from './ContainerTrend'
import { composeName, eventLabels, formattedSample, healthLabels, stateLabels } from './labels'

export function showRuntimeContainer(path: string, uid: string, diagnostics: boolean, name?: string) {
  openDetail(name ?? translate('container_monitor.details'), (stamp, signal) =>
    <ContainerDetail path={path} uid={uid} stamp={stamp} signal={signal} diagnostics={diagnostics} />)
}

function ContainerDetail({ path, uid, stamp, signal, diagnostics }: {
  path: string; uid: string; stamp: number; signal: AbortSignal; diagnostics: boolean
}) {
  const target = path + '/containers/' + encodeURIComponent(uid)
  const result = useResourceRead(target, readRuntimeContainer, signal)
  const [range, setRange] = useState<ContainerWindow>('15m')
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error' && (!(result.error instanceof ConsoleRequestError) || result.error.status !== 404)) {
    return <p role="alert">{requestErrorMessage(result.error)}</p>
  }
  const item = result.state === 'ready' ? result.data : undefined
  return <div className="container-monitor-workspace">
    {item ? <DetailFields fields={[
      [translate('ui.name'), item.name],
      [translate('container_monitor.container_id'), item.id],
      [translate('container_monitor.compose_project'), composeName(item.compose_project)],
      [translate('container_monitor.service'), item.compose_service],
      [translate('container_monitor.image_id'), item.image_id ? 'sha256:' + item.image_id : undefined],
      [translate('ui.status'), stateLabels[item.state]],
      [translate('container_monitor.health'), healthLabels[item.health]],
      [translate('pod.restarts'), amount(item.restarts)],
      [translate('container_monitor.exit_code'), item.exit_code],
      [translate('container_monitor.oom'), item.oom_killed ? translate('container_monitor.event_oom') : '—'],
      [translate('pod.created'), dateText(item.created_at)],
      [translate('container_monitor.started'), item.started_at ? dateText(item.started_at) : undefined],
      [translate('pod.cpu'), formattedSample(item.usage, 'cpu_milli')],
      [translate('pod.memory'), formattedSample(item.usage, 'memory_bytes')],
      [translate('pod.receive'), formattedSample(item.usage, 'rx_bytes_per_second')],
      [translate('pod.transmit'), formattedSample(item.usage, 'tx_bytes_per_second')],
      [translate('pod.metric_at'), item.usage ? dateText(item.usage.at) : undefined],
    ]} /> : <p role="status">{translate('container_monitor.historical_container', uid.slice(0, 12))}</p>}
    <ContainerDetailsEvents target={target} />
    <ContainerTrend path={path} uid={uid} range={range} onRange={setRange} />
    {item?.started_at && diagnostics ? <ContainerDiagnostics path={target} stamp={stamp} signal={signal} /> : null}
  </div>
}

function ContainerDetailsEvents({ target }: { target: string }) {
  const events = useMonitorRead(target + '/events', readContainerEvents, 35_000)
  return <section className="container-monitor-panel">
    <h2>{translate('container_monitor.events')}</h2>
    {events?.failed ? <p role="alert">{requestErrorMessage(events.error)}</p> : null}
    {events?.data?.length ? <ul className="container-monitor-events">{events.data.map((event) =>
      <li key={event.at + '/' + event.code}><strong>{eventLabels[event.code]}</strong><time dateTime={event.at}>{dateText(event.at)}</time></li>)}</ul> :
      events?.data ? <p className="minor">{translate('container_monitor.no_events')}</p> : null}
  </section>
}
