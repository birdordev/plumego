import { translate } from '../../../../shared/i18n/runtime'
import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '../../../../shared/api/requests'
import { statuses } from '../../../../shared/display/status-labels'
import { timestamp } from '../../../../shared/display/time'
import { readOperationEvents } from './api'
import type { OperationEvent, OperationEvents } from './schema'
import { followOperationEvents } from './stream'

export function OperationTimeline({ initial, target, signal, reload }: {
  initial: OperationEvents; target: string; signal: AbortSignal; reload: () => void
}) {
  const [pages, setPages] = useState([initial])
  const [updates, setUpdates] = useState<OperationEvent[]>([])
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState('')
  const [live, setLive] = useState('')
  const [cursorConflict, setCursorConflict] = useState(false)
  const source = useRef<AbortController>(null)
  const last = pages.at(-1)
  const latestStatus = (updates.at(-1) ?? last?.events.at(-1))?.status
  const finished = latestStatus === 'succeeded' || latestStatus === 'failed'

  useEffect(() => {
    function disconnect() {
      source.current?.abort()
      source.current = null
    }
    function onAbort() {
      disconnect()
      setLive('')
    }
    signal.addEventListener('abort', onAbort)
    return () => {
      signal.removeEventListener('abort', onAbort)
      disconnect()
    }
  }, [signal, target])

  async function loadMore() {
    if (!last?.has_more || loading || signal.aborted) return
    setLoading(true)
    setError('')
    try {
      const page = await readOperationEvents(target, signal, last.next_after)
      if (!signal.aborted) setPages((previous) => [...previous, page])
    } catch (failure) {
      if (!signal.aborted) setError(requestErrorMessage(failure))
    } finally {
      if (!signal.aborted) setLoading(false)
    }
  }

  function stop() {
    source.current?.abort()
    source.current = null
    setLive('')
  }

  async function start() {
    if (!last || last.has_more || source.current || cursorConflict || signal.aborted) return
    const controller = new AbortController()
    source.current = controller
    setError('')
    setLive(translate('ui.connecting'))
    try {
      const latest = updates.at(-1) ?? last.events.at(-1)
      const result = await followOperationEvents({ target, after: latest?.sequence ?? last.next_after,
        fingerprint: latest?.cursor_fingerprint,
        signal: AbortSignal.any([signal, controller.signal]),
        onState: (state) => {
          if (source.current === controller) setLive(state === 'connected'
            ? translate('ui.tracking_new_events') : translate('ui.connection_aborted_continuing'))
        },
        onEvent: (event) => {
          if (source.current === controller) setUpdates((previous) => [...previous, event])
        },
      })
      if (source.current !== controller) return
      if (result === 'access-revoked') setError(translate('ui.project_access_has_been_lost'))
      if (result === 'invalid') setError(translate('ui.could_not_read_operation_event_reread_updated_details'))
      if (result === 'unavailable') setError(translate('ui.i_can_t_track_it_for_now_reopenable_or_read_the_latest_details'))
      if (result === 'cursor-ahead' || result === 'cursor-diverged') {
        setCursorConflict(true)
        setError(result === 'cursor-ahead'
          ? translate('ui.operation_event_cursor_ahead')
          : translate('ui.operation_event_cursor_diverged'))
      }
    } catch {
      if (source.current === controller) setError(translate('ui.i_can_t_track_it_for_now_reopenable_or_read_the_latest_details'))
    } finally {
      if (source.current === controller) stop()
    }
  }

  return <>
    <h2>{translate('ui.status_record')}</h2>
    <ol>{[...pages.flatMap((page) => page.events), ...updates].map((event) =>
      <li key={event.sequence}>{timestamp(event.recorded_at)} {statuses[event.status] || event.status}</li>)}</ol>
    {last?.has_more ? <button type="button" disabled={loading} onClick={() => void loadMore()}>{translate('ui.load_more_events')}</button> : null}
    {!last?.has_more && (!finished || updates.length > 0) ? <div className="row-actions">
      {live ? <button type="button" onClick={stop}>{translate('ui.stop_tracking')}</button>
        : !finished && !cursorConflict ? <button type="button" onClick={() => void start()}>{translate('ui.real_time_tracking')}</button> : null}
      {cursorConflict || updates.length > 0 ? <button type="button" onClick={reload}>{translate('ui.read_the_latest_details')}</button> : null}
      {live ? <span role="status">{live}</span> : null}
    </div> : null}
    {error ? <p role="alert" className="notice" data-error="true">{error}</p> : null}
  </>
}
