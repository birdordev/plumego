import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'
import { readHost } from '../api'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { hostStatus } from '../labels'
import { listBatches, listPlans } from './api'
import { planLabels, type Mode, type Source } from './schema'
import './evacuation.css'

export default function EvacuationWorkspace({ target, signal, initialTab, back, refresh, start, restore, draftError, open }: {
  target: string; signal: AbortSignal; initialTab: Mode; back: () => void; refresh: (tab: Mode) => void
  start?: (source: Source) => void; restore?: () => void; draftError?: string; open: (mode: Mode, id: string) => void
}) {
  const [tab, setTab] = useState(initialTab)
  const result = useResourceRead(target, readHost, signal)
  const host = result.state === 'ready' ? result.data : undefined
  const mode: Mode | undefined = host?.fence_state === 'fenced' ? 'batch'
    : host && (!host.fence_state || host.fence_state === 'pending') ? 'plan' : undefined
  return <>
    {host && <DetailFields fields={[
      [translate('ui.host'), host.id], [translate('ui.site'), host.site], [translate('ui.current_status'), hostStatus(host)], [translate('ui.current_host_version'), host.revision],
    ]} />}
    <div className="row-actions">
      <button type="button" onClick={back}>{translate('ui.back_to_host_fencing')}</button>
      <button type="button" onClick={() => refresh(tab)}>{translate('ui.refresh_the_evacuation_desk')}</button>
      {restore && <button type="button" onClick={restore}>{translate('ui.reinstatement_of_original_application')}</button>}
      {start && host && mode && <button type="button" className="primary" onClick={() => start({
        mode, host_revision: host.revision, source_fence_generation: host.generation + (host.fence_state ? 0 : 1),
      })}>{mode === 'plan' ? translate('ui.registration_of_evacuation_plans') : translate('ui.request_for_evacuation')}</button>}
    </div>
    {result.state === 'loading' && <p role="status">{translate('ui.reading_host')}</p>}
    {result.state === 'error' && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {draftError && <p role="alert">{draftError}</p>}
    {start && host && !mode && <p>{translate('ui.the_host_s_current_status_only_allows_access_to_existing_evacuati')}</p>}
    <div className="row-actions" role="group" aria-label={translate('ui.evacuate_history')}>
      <button type="button" aria-pressed={tab === 'batch'} onClick={() => setTab('batch')}>{translate('ui.evacuate_batch')}</button>
      <button type="button" aria-pressed={tab === 'plan'} onClick={() => setTab('plan')}>{translate('ui.evacuate_plan')}</button>
    </div>
    {tab === 'batch' ? <PagedResults key="batch" target={target} read={listBatches} signal={signal}>{(items) => items.length
      ? <ul className="evacuation-list">{items.map((item) => <li key={item.id}>
        <span>{timestamp(item.recorded_at)}{(' ' + translate('ui.substitute') + ' ')}{item.source_fence_generation} · {item.requester}</span>
        <button type="button" onClick={() => open('batch', item.id)}>{item.id}</button>
      </li>)}</ul> : <p>{translate('ui.there_were_no_evacuations')}</p>}</PagedResults>
      : <PagedResults key="plan" target={target} read={listPlans} signal={signal}>{(items) => items.length
        ? <ul className="evacuation-list">{items.map((item) => <li key={item.id}>
          <span>{planLabels[item.status]} · {timestamp(item.recorded_at)}{(' ' + translate('ui.substitute') + ' ')}{item.source_fence_generation} · {item.requester}</span>
          <button type="button" onClick={() => open('plan', item.id)}>{item.id}</button>
        </li>)}</ul> : <p>{translate('ui.there_are_no_evacuation_plans')}</p>}</PagedResults>}
  </>
}
