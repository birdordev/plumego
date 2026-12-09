import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { openDetail } from '@/shared/detail/store'
import { PodDetails } from './PodDetails'
import { translate } from '@/shared/i18n/runtime'
import { readOverview, readScopes, states } from './api'
import { amount, podState } from './labels'
import { OverviewCards } from './OverviewCards'
import { PodEvents } from './PodEvents'
import { PodList } from './PodList'
import { TrendPanel, windows, type WindowChoice } from './TrendPanel'
import { useMonitorRead } from './useMonitorRead'
import './styles.css'

type Props = { base: string; admin: boolean; filters: string; commitFilters: (filters: string) => string }

export default function PodMonitorPage(props: Props) {
  return <Monitor key={props.base} {...props} />
}

function Monitor({ base, filters, commitFilters, admin }: Props) {
  const [page, setPage] = useState('')
  const root = base + '/pod-monitor'
  const scopes = useMonitorRead(root + '/scopes' + page, readScopes, 30_000)
  const query = new URLSearchParams(filters)
  const cluster = query.get('cluster') ?? scopes?.data?.items[0]?.cluster
  const namespace = query.get('namespace') ?? scopes?.data?.items[0]?.namespace
  const selected = cluster && namespace ? cluster + '/' + namespace : ''
  const path = cluster && namespace ? root + '/clusters/' + encodeURIComponent(cluster) + '/namespaces/' + encodeURIComponent(namespace) : ''
  const range = query.get('window') ?? ''
  const window: WindowChoice = Object.hasOwn(windows, range) ? range as WindowChoice : '15m'
  const overview = useMonitorRead(path && path + '/overview', readOverview, 15_000)
  const items = scopes?.data?.items ?? []
  const nextCluster = scopes?.data?.next_cluster
  const nextNamespace = scopes?.data?.next_namespace
  const update = (values: Record<string, string>) => {
    const next = new URLSearchParams(filters)
    for (const [key, value] of Object.entries(values)) {
      if (value) next.set(key, value)
      else next.delete(key)
    }
    commitFilters(next.toString())
  }
  const podFilters = new URLSearchParams()
  for (const name of ['q', 'state', 'node', 'uid']) {
    const value = query.get(name)
    if (value) podFilters.set(name, value)
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    update({ q: String(form.get('q') ?? '').trim(), node: String(form.get('node') ?? '').trim() })
  }
  return <div className="pod-workspace">
    <div className="pod-toolbar">
      <label>{translate('pod.scope')}<select value={selected} disabled={!items.length}
        onChange={(event) => { const [cluster, namespace] = event.target.value.split('/'); update({ cluster, namespace, q: '', node: '', state: '', uid: '' }) }}>
        {!selected ? <option value="">{translate('pod.no_scope')}</option> : null}
        {selected && !items.some((scope) => scope.cluster + '/' + scope.namespace === selected) ? <option value={selected}>{namespace}</option> : null}
        {items.map((scope) => <option key={scope.cluster + '/' + scope.namespace} value={scope.cluster + '/' + scope.namespace}>
          {translate('pod.scope_option', scope.site, scope.namespace)}
        </option>)}
      </select></label>
      {nextCluster && nextNamespace ? <button type="button" onClick={() => {
        setPage('?' + new URLSearchParams({ cluster: nextCluster, namespace: nextNamespace }))
      }}>{translate('ui.next_page')}</button> : null}
      {page ? <button type="button" onClick={() => setPage('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    {scopes?.failed ? <p role="alert">{requestErrorMessage(scopes.error)}</p> : null}
    {!scopes ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {scopes?.data && !path ? <p className="pod-panel">{translate('pod.no_scope')}</p> : null}
    {overview?.failed ? <p role="alert">{requestErrorMessage(overview.error)}</p> : null}
    {overview?.data ? <OverviewCards data={overview.data} showUnhealthy={() => update({ state: 'unhealthy' })} /> : null}
    {path ? <>
      <div className="pod-stage">
        <TrendPanel key={path} path={path} range={window} external={overview?.data?.scope.history_available} onRange={(value) => update({ window: value })} />
        <section className="pod-panel">
          <h2>{translate('pod.distribution')}</h2>
          {overview?.data && states.map((state) => <button type="button" key={state} className="pod-state-row"
            aria-pressed={query.get('state') === state} onClick={() => update({ state: query.get('state') === state ? '' : state })}>
            <span className="pod-status" data-state={state}>{podState[state]}</span><strong>{amount(overview.data?.[state] ?? 0)}</strong>
          </button>)}
          <PodEvents path={path} onSelect={(uid, name) => openDetail(name, (_stamp, signal) =>
            <PodDetails path={path + '/pods/' + encodeURIComponent(uid)} signal={signal} admin={admin} />)} />
        </section>
      </div>
      <form className="pod-toolbar" onSubmit={submit} key={path + '?' + podFilters.toString()}>
        <label>{translate('pod.search')}<input name="q" defaultValue={query.get('q') ?? ''} maxLength={128} /></label>
        <label>{translate('pod.node')}<input name="node" defaultValue={query.get('node') ?? ''} maxLength={253} /></label>
        <button type="submit">{translate('pod.apply')}</button>
        {query.get('uid') ? <span>{translate('pod.filtered_uid', query.get('uid') ?? '')}</span> : null}
        {podFilters.size ? <button type="button" onClick={() => update({ state: '', q: '', node: '', uid: '' })}>{translate('pod.reset')}</button> : null}
      </form>
      <PodList path={path} filter={podFilters.toString()} admin={admin} />
    </> : null}
  </div>
}
