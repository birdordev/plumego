import { translate } from '../../../shared/i18n/runtime'
import { formatList } from '../../../shared/display/list'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { openDetail } from '../../../shared/detail/store'
import { timestamp } from '../../../shared/display/time'
import { request } from '../../session/client'
import { BacklogTable } from './BacklogTable'
import { backlogSchema } from './schema'

const readBacklog = (target: string, signal: AbortSignal) => request(target, { signal }, backlogSchema)

export function showOperationBacklog(base: string, filters: string) {
  const current = new URLSearchParams(filters)
  const query = new URLSearchParams()
  for (const name of ['account', 'region']) {
    const value = current.get(name)
    if (value) query.set(name, value)
  }
  const target = base + '/operation-backlog' + (query.size ? '?' + query : '')
  openDetail(translate('ui.backlog_of_operations'), (stamp, signal) => <BacklogDrawer key={stamp} target={target}
    signal={signal} account={query.get('account')} region={query.get('region')} />)
}

function BacklogDrawer({ target, signal, account, region }: {
  target: string; signal: AbortSignal; account: string | null; region: string | null
}) {
  const [refresh, setRefresh] = useState(0)
  const scope = formatList([account && translate('ui.account_0', account), region && translate('ui.region_0', region)].filter((label) => label !== null))
  return <>
    <p>{scope ? translate('ui.operation_backlog_filtered_scope', scope) : translate('ui.operation_backlog_project_scope')}</p>
    <BacklogContent key={refresh} target={target} signal={signal} onRefresh={() => setRefresh((value) => value + 1)} />
  </>
}

function BacklogContent({ target, signal, onRefresh }: { target: string; signal: AbortSignal; onRefresh: () => void }) {
  const result = useResourceRead(target, readBacklog, signal)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_operation_backlog')}</p>
  if (result.state === 'error') return <>
    <p className="notice" data-error="true" role="alert">{requestErrorMessage(result.error)}</p>
    <button type="button" onClick={onRefresh}>{translate('ui.try_again')}</button>
  </>
  return <>
    <div className="row-actions">
      <p>{translate('ui.operation_backlog_observed_at', timestamp(result.data.as_of))}</p>
      <button type="button" onClick={onRefresh}>{translate('ui.refresh_snapshot')}</button>
    </div>
    <BacklogTable report={result.data} />
  </>
}
