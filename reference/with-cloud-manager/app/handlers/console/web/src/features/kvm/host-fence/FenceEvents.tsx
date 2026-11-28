import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import type { FenceHistory } from './schema'
import { labels } from './state'

export function FenceEvents({ events }: Pick<FenceHistory, 'events'>) {
  return <section aria-label={translate('ui.fencing_events')}>
    <h3>{translate('ui.recent_fencing_events')}</h3>
    {events.length === 0 ? <p>{translate('ui.no_fencing_events')}</p> : <ConsoleTable
      columns={[translate('ui.operation'), translate('ui.executor'), translate('ui.host_version'), translate('ui.substitute_61192975'), translate('ui.time'), translate('ui.evidence_sha_256'), translate('ui.replace_proxy')]}
      rows={events.map((event) => ({ key: String(event.revision), cells: [
        labels[event.action], event.actor, event.revision, event.generation, timestamp(event.occurred_at),
        event.evidence_sha256, event.replacement_agent,
      ] }))} />}
  </section>
}
