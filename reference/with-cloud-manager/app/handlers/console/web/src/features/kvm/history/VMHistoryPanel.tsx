import { useCallback, useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import { vmStatus } from '../labels'
import { readVMHistory, type VMHistory } from './api'
import { vmHistoryAction } from './labels'

type Props = { target: string; vm: string; signal: AbortSignal; back: () => void }

export default function VMHistoryPanel({ target, vm, signal, back }: Props) {
  const [cursors, setCursors] = useState<string[]>([])
  const after = cursors.at(-1)
  const result = useResourceRead(target, readVMHistory, signal)
  const first = result.state === 'ready' && result.data.vm_id === vm ? result.data : undefined
  const next = (cursor: string) => setCursors((current) => [...current, cursor])
  return <>
    <button type="button" onClick={back}>{translate('kvm.history.back')}</button>
    {first ? (after ? <FollowupPage key={after} target={target} signal={signal} first={first} after={after} next={next}
      previous={() => setCursors((current) => current.slice(0, -1))} /> : <EventPage page={first} next={next} />) :
      <HistoryReadStatus state={result.state} error={result.state === 'error' ? result.error : undefined} />}
  </>
}

function FollowupPage({ target, signal, first, after, next, previous }: Pick<Props, 'target' | 'signal'> & {
  first: VMHistory; after: string; next: (cursor: string) => void; previous: () => void
}) {
  const read = useCallback((path: string, requestSignal: AbortSignal) => readVMHistory(path, requestSignal, after), [after])
  const result = useResourceRead(target, read, signal)
  const page = result.state === 'ready' && result.data.vm_id === first.vm_id &&
    result.data.snapshot_revision === first.snapshot_revision ? result.data : undefined
  return <>
    <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>
    {page ? <EventPage page={page} next={next} /> :
      <HistoryReadStatus state={result.state} error={result.state === 'error' ? result.error : undefined} />}
  </>
}

function EventPage({ page, next }: { page: VMHistory; next: (cursor: string) => void }) {
  const { next: cursor } = page
  return <>
    {page.events.length === 0 ? <p>{translate('kvm.history.empty')}</p> : <ConsoleTable
        columns={[translate('ui.version_5f76b2bf'), translate('ui.operation'), translate('ui.status'), translate('ui.executor'),
          translate('ui.cebu_host'), translate('ui.place_id'), translate('ui.recent_observations'), translate('ui.time')]}
        rows={page.events.map((event) => ({ key: event.revision, cells: [
          event.revision, vmHistoryAction(event.action), vmStatus(event.state), event.actor,
          event.host, event.placement_id, event.observation, timestamp(event.occurred_at),
        ] }))} />}
    {cursor && <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button>}
  </>
}

function HistoryReadStatus({ state, error }: { state: 'loading' | 'ready' | 'error'; error?: unknown }) {
  return state === 'loading' ? <p role="status">{translate('ui.loading_21bd738e')}</p> :
    <p role="alert" className="notice" data-error="true">
      {state === 'error' ? requestErrorMessage(error) : translate('ui.invalid_api_response')}
    </p>
}
