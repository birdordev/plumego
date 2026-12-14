import { useState } from 'react'
import { readScopes } from '@/features/pod-monitor/api'
import { requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { translate } from '@/shared/i18n/runtime'
import { PodThresholdRules } from './PodThresholdRules'

export function PodThresholdPanel({ base }: { base: string }) {
  const [cursor, setCursor] = useState({ cluster: '', namespace: '' })
  const [selected, select] = useState('')
  const root = base + '/pod-monitor'
  const params = new URLSearchParams(cursor.cluster ? cursor : {})
  const page = useMonitorRead(root + '/scopes?' + params, readScopes, 30_000)
  const scopes = page?.data?.items ?? []
  const scope = scopes.find((item) => item.cluster + '/' + item.namespace === selected)
  const nextCluster = page?.data?.next_cluster
  const nextNamespace = page?.data?.next_namespace
  return <section aria-label={translate('pod_threshold.title')}>
    <h4>{translate('pod_threshold.title')}</h4>
    {!page ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {page?.failed ? <p role="alert">{requestErrorMessage(page.error)}</p> : null}
    {scopes.length ? <label>{translate('pod.scope')}
      <select value={scope ? selected : ''} onChange={(event) => select(event.target.value)}>
        <option value="">{translate('pod_threshold.choose')}</option>
        {scopes.map((item) => <option key={item.cluster + '/' + item.namespace} value={item.cluster + '/' + item.namespace}
          disabled={item.source_status === 'revoked'}>{item.site} · {item.cluster} / {item.namespace}</option>)}
      </select>
    </label> : page?.data ? <p>{translate('pod.no_scope')}</p> : null}
    {cursor.cluster ? <button type="button" onClick={() => {
      select('')
      setCursor({ cluster: '', namespace: '' })
    }}>{translate('ui.back_to_first_page')}</button> : null}
    {nextCluster && nextNamespace ? <button type="button" onClick={() => {
      select('')
      setCursor({ cluster: nextCluster, namespace: nextNamespace })
    }}>{translate('ui.next_page')}</button> : null}
    {scope && scope.source_status !== 'revoked' ? <PodThresholdRules key={selected}
      target={root + '/clusters/' + encodeURIComponent(scope.cluster) + '/namespaces/' +
        encodeURIComponent(scope.namespace) + '/threshold-rules'} /> : null}
  </section>
}
