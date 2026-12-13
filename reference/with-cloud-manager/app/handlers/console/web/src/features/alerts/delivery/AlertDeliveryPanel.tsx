import { useState } from 'react'
import { projectURL } from '@/features/session/project'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { translate } from '@/shared/i18n/runtime'
import { readDeliveryFailures, retryAlertDelivery, type AlertDeliveryFailure } from './api'
import { DeliveryFailureTable } from './DeliveryFailureTable'

export function AlertDeliveryPanel() {
  const target = projectURL() + '/alert-delivery-failures'
  const [history, setHistory] = useState(false)
  const [cursor, setCursor] = useState('')
  const [generation, setGeneration] = useState(0)
  const [notice, setNotice] = useState('')
  const params = new URLSearchParams({ view: history ? 'history' : 'failed' })
  if (cursor) params.set('cursor', cursor)
  const url = target + '?' + params.toString()
  const select = (showHistory: boolean) => {
    setHistory(showHistory)
    setCursor('')
    setNotice('')
  }
  return <section aria-label={translate('alert_delivery.title')}>
    <h3>{translate('alert_delivery.title')}</h3>
    <p>{translate('alert_delivery.help')}</p>
    <div className="row-actions">
      <button type="button" aria-pressed={!history} onClick={() => select(false)}>{translate('alert_delivery.failed')}</button>
      <button type="button" aria-pressed={history} onClick={() => select(true)}>{translate('alert_delivery.history')}</button>
      <button type="button" onClick={() => setGeneration((value) => value + 1)}>{translate('ui.refresh_list')}</button>
    </div>
    {notice ? <p role="status">{notice}</p> : null}
    <DeliveryPage key={url + '/' + generation} path={url} target={target} history={history} paged={cursor !== ''}
      onPage={setCursor} onRetry={(id) => {
        setNotice(translate('alert_delivery.requeued', id))
        setCursor('')
        setGeneration((value) => value + 1)
      }} />
  </section>
}

function DeliveryPage({ path, target, history, paged, onPage, onRetry }: {
  path: string
  target: string
  history: boolean
  paged: boolean
  onPage: (cursor: string) => void
  onRetry: (id: string) => void
}) {
  const state = useResourceRead(path, readDeliveryFailures)
  const [selected, setSelected] = useState<AlertDeliveryFailure>()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  async function confirm(item: AlertDeliveryFailure) {
    setError('')
    setPending(true)
    try {
      const receipt = await retryAlertDelivery(target, item)
      onRetry(receipt.id)
    } catch (reason: unknown) {
      setError(requestErrorMessage(reason))
    } finally {
      setPending(false)
    }
  }
  if (state.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (state.state === 'error') return <p role="alert">{requestErrorMessage(state.error)}</p>
  return <>
    <DeliveryFailureTable items={state.data.items} history={history} busy={pending} onRetry={(item) => {
      setError('')
      setSelected(item)
    }} />
    {selected ? <fieldset disabled={pending}>
      <legend>{translate('alert_delivery.confirm', selected.id, selected.sink)}</legend>
      <button type="button" onClick={() => { void confirm(selected) }}>{translate('alert_delivery.confirm_retry')}</button>
      <button type="button" onClick={() => { setSelected(undefined); setError('') }}>{translate('alert_delivery.keep_failed')}</button>
    </fieldset> : null}
    {error ? <p role="alert">{error}</p> : null}
    <div className="row-actions">
      {paged ? <button type="button" disabled={pending} onClick={() => onPage('')}>{translate('ui.back_to_first_page')}</button> : null}
      {state.data.next ? <button type="button" disabled={pending} onClick={() => onPage(state.data.next ?? '')}>{translate('ui.next_page')}</button> : null}
    </div>
  </>
}
