import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readEvents } from './api'
import { amount, dateText } from '@/shared/display/monitoring-values'
import { useMonitorRead } from '@/shared/api/useMonitorRead'

export function PodEvents({ path, onSelect }: { path: string; onSelect?: (uid: string, name: string) => void }) {
  const result = useMonitorRead(path + '/events', readEvents, 20_000)
  const items = result?.data?.items ?? []
  return <section className="pod-event-section">
    <h3>{onSelect ? translate('pod.recent_warnings') : translate('pod.timeline')}</h3>
    {result?.failed ? <p role="alert">{requestErrorMessage(result.error)}</p> : null}
    {!result ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {result?.data && items.length === 0 ? <p className="minor">{translate('pod.no_events')}</p> : null}
    {items.length ? <ul className="pod-event-list">{items.slice(0, onSelect ? 6 : 50).map((item) => <li key={item.uid}>
      <div>
        <strong>{item.reason}</strong>
        {onSelect ? <button type="button" className="pod-link" onClick={() => onSelect(item.pod_uid, item.pod_name)}>{item.pod_name}</button> : null}
      </div>
      <span className="minor">{translate('pod.event_at', dateText(item.at), amount(item.count))}</span>
    </li>)}</ul> : null}
  </section>
}
