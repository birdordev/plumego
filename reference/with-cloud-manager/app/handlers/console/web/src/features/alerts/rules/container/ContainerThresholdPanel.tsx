import { useState } from 'react'
import { containerSourceURL, readContainerSources } from '@/features/container-monitor/api'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { translate } from '@/shared/i18n/runtime'
import { ContainerThresholdRules } from './ContainerThresholdRules'

export function ContainerThresholdPanel({ base }: { base: string }) {
  const [after, setAfter] = useState('')
  const [selection, select] = useState('')
  const query = new URLSearchParams(after ? { after } : {})
  const page = useMonitorRead(base + '/container-monitor/sources?' + query, readContainerSources, 30_000)
  const items = page?.data?.items ?? []
  const source = items.find((item) => item.connector + '/' + item.engine === selection)
  function changePage(cursor: string) {
    select('')
    setAfter(cursor)
  }
  return <section aria-label={translate('container_threshold.title')}>
    <h4>{translate('container_threshold.title')}</h4>
    {!page ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {page?.failed ? <p role="alert">{requestErrorMessage(page.error)}</p> : null}
    {items.length ? <label>{translate('container_threshold.source')}
      <select value={source ? selection : ''} onChange={(event) => select(event.target.value)}>
        <option value="">{translate('container_threshold.choose')}</option>
        {items.map((item) => <option key={item.connector + '/' + item.engine} value={item.connector + '/' + item.engine}
          disabled={item.status === 'revoked'}>
          {item.connector} / {item.engine} · {[item.runtime, item.colima, item.namespace].filter(Boolean).join(' / ')}
        </option>)}
      </select>
    </label> : page?.data ? <p>{translate('container_threshold.empty')}</p> : null}
    {after ? <button type="button" onClick={() => changePage('')}>{translate('ui.back_to_first_page')}</button> : null}
    {page?.data?.next ? <button type="button" onClick={() => changePage(page.data?.next ?? '')}>{translate('ui.next_page')}</button> : null}
    {source && source.status !== 'revoked' ? <ContainerThresholdRules key={selection}
      target={containerSourceURL(base, source.connector, source.engine) + '/threshold-rules'} /> : null}
  </section>
}
