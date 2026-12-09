import { useState, type FormEvent } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { MonitoringLinks } from '@/shared/components/MonitoringLinks'
import { openDetail } from '@/shared/detail/store'
import { PodDetails } from './PodDetails'
import { translate } from '@/shared/i18n/runtime'
import { readOverview, readScopes, states } from './api'
import { podState } from './labels'
import { amount } from '@/shared/display/monitoring-values'
import { OverviewCards } from './OverviewCards'
import { PodEvents } from './PodEvents'
import { PodList } from './PodList'
import { showScopeBinding } from './ScopeBinding'
import { TrendPanel, windows, type WindowChoice } from './TrendPanel'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import './styles.css'

type Props = { base: string; project: string; admin: boolean; filters: string; commitFilters: (filters: string) => string }

export default function PodMonitorPage(props: Props) {
  return <Monitor key={props.base} {...props} />
}

function Monitor({ base, project, filters, commitFilters, admin }: Props) {
  const [cursor, setCursor] = useState({ connector: '', cluster: '', namespace: '' })
  const [revision, refreshScopes] = useState(0)
  const root = base + '/pod-monitor'
  const query = new URLSearchParams(filters)
  const connector = query.get('connector') ?? ''
  const scopeQuery = new URLSearchParams()
  if (connector) scopeQuery.set('connector', connector)
  const paginated = cursor.connector === connector && Boolean(cursor.cluster)
  if (paginated) {
    scopeQuery.set('cluster', cursor.cluster)
    scopeQuery.set('namespace', cursor.namespace)
  }
  const scopes = useMonitorRead(root + '/scopes?' + scopeQuery, readScopes, 30_000, revision)
  const items = scopes?.data?.items ?? []
  const requestedCluster = query.get('cluster')
  const requestedNamespace = query.get('namespace')
  const matching = items.find((item) => (!requestedCluster || item.cluster === requestedCluster) &&
    (!requestedNamespace || item.namespace === requestedNamespace))
  const cluster = requestedCluster ?? matching?.cluster
  const namespace = requestedNamespace ?? matching?.namespace
  const selected = cluster && namespace ? cluster + '/' + namespace : ''
  const path = cluster && namespace ? root + '/clusters/' + encodeURIComponent(cluster) + '/namespaces/' + encodeURIComponent(namespace) : ''
  const range = query.get('window') ?? ''
  const window: WindowChoice = Object.hasOwn(windows, range) ? range as WindowChoice : '15m'
  const overview = useMonitorRead(path && path + '/overview', readOverview, 15_000)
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
  for (const name of ['q', 'state', 'node', 'uid', 'owner', 'sort']) {
    const value = query.get(name)
    if (value) podFilters.set(name, value)
  }
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const form = new FormData(event.currentTarget)
    update({ q: String(form.get('q') ?? '').trim(), node: String(form.get('node') ?? '').trim(), sort: String(form.get('sort') ?? '') })
  }
  return <div className="pod-workspace">
    <MonitoringLinks project={project} current="pod-monitor" />
    <div className="pod-toolbar">
      <label>{translate('pod.scope')}<select value={selected} disabled={!items.length}
        onChange={(event) => { const [cluster, namespace] = event.target.value.split('/'); update({ cluster, namespace, q: '', node: '', state: '', uid: '', owner: '' }) }}>
        {!selected ? <option value="">{translate('pod.no_scope')}</option> : null}
        {selected && !items.some((scope) => scope.cluster + '/' + scope.namespace === selected) ? <option value={selected}>{namespace}</option> : null}
        {items.map((scope) => <option key={scope.cluster + '/' + scope.namespace} value={scope.cluster + '/' + scope.namespace}>
          {translate('pod.scope_option', scope.site, scope.namespace)}
        </option>)}
      </select></label>
      {nextCluster && nextNamespace ? <button type="button" onClick={() => {
        setCursor({ connector, cluster: nextCluster, namespace: nextNamespace })
      }}>{translate('ui.next_page')}</button> : null}
      {paginated ? <button type="button" onClick={() => setCursor({ connector, cluster: '', namespace: '' })}>{translate('ui.back_to_first_page')}</button> : null}
      {connector ? <button type="button" onClick={() => update({ connector: '', cluster: '', namespace: '', uid: '', owner: '' })}>{translate('pod.all_connectors')}</button> : null}
      {admin ? <button type="button" onClick={() => showScopeBinding(root + '/scopes', connector, (scope) => {
        setCursor({ connector: '', cluster: '', namespace: '' })
        refreshScopes((value) => value + 1)
        update({ cluster: scope.cluster, namespace: scope.namespace, connector: '', uid: '', owner: '', q: '', node: '', state: '' })
      })}>{translate('pod.bind_scope')}</button> : null}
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
        <label>{translate('pod.sort')}<select name="sort" defaultValue={query.get('sort') ?? ''}>
          <option value="">{translate('pod.uid')}</option><option value="name">{translate('ui.name')}</option>
          <option value="state">{translate('ui.status')}</option>
        </select></label>
        <button type="submit">{translate('pod.apply')}</button>
        {query.get('uid') ? <span>{translate('pod.filtered_uid', query.get('uid') ?? '')}</span> : null}
        {query.get('owner') ? <span>{translate('pod.filtered_owner', query.get('owner') ?? '')}</span> : null}
        {podFilters.size ? <button type="button" onClick={() => update({ state: '', q: '', node: '', uid: '', owner: '', sort: '' })}>{translate('pod.reset')}</button> : null}
      </form>
      <PodList path={path} filter={podFilters.toString()} admin={admin} />
    </> : null}
  </div>
}
