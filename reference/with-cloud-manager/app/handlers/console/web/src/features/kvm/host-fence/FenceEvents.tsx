import { translate } from '../../../shared/i18n/runtime'
import { useCallback, useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import { readFence } from './api'
import type { FenceHistory } from './schema'
import { labels } from './state'

type Props = { first: FenceHistory; target: string; signal: AbortSignal }

export function FenceEvents(props: Props) {
  const [cursors, setCursors] = useState<string[]>([])
  const after = cursors.at(-1)
  const next = (cursor: string) => setCursors((current) => [...current, cursor])
  return <section aria-label={translate('ui.fencing_events')}>
    <h3>{translate('ui.fencing_history')}</h3>
    {after ? <FollowupPage key={after} {...props} after={after} next={next}
      previous={() => setCursors((current) => current.slice(0, -1))} /> :
      <EventPage page={props.first} next={next} />}
  </section>
}

function FollowupPage({ first, target, signal, after, next, previous }: Props & {
  after: string; next: (cursor: string) => void; previous: () => void
}) {
  const read = useCallback((path: string, requestSignal: AbortSignal) => readFence(path, requestSignal, after), [after])
  const result = useResourceRead(target, read, signal)
  if (result.state === 'ready' && result.data.host.uuid === first.host.uuid &&
    result.data.snapshot_revision === first.snapshot_revision) {
    return <EventPage page={result.data} next={next} previous={previous} />
  }
  return <>
    {result.state === 'loading' ? <p role="status">{translate('ui.loading_fencing_records')}</p> :
      <p role="alert" className="notice" data-error="true">
        {result.state === 'error' ? requestErrorMessage(result.error) : translate('ui.invalid_api_response')}
      </p>}
    <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>
  </>
}

function EventPage({ page, next, previous }: { page: FenceHistory; next: (cursor: string) => void; previous?: () => void }) {
  const { events, next: cursor } = page
  return <>
    {events.length === 0 ? <p>{translate('ui.no_fencing_events')}</p> : <ConsoleTable
      columns={[translate('ui.operation'), translate('ui.executor'), translate('ui.host_version'), translate('ui.substitute_61192975'), translate('ui.time'), translate('ui.evidence_sha_256'), translate('ui.replace_proxy')]}
      rows={events.map((event) => ({ key: String(event.revision), cells: [
        labels[event.action], event.actor, event.revision, event.generation, timestamp(event.occurred_at),
        event.evidence_sha256, event.replacement_agent,
      ] }))} />}
    {(previous || cursor) && <div className="row-actions">
      {previous && <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>}
      {cursor && <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button>}
    </div>}
  </>
}
