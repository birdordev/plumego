import { useState } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '@/shared/api/requests'
import { useMonitorRead } from '@/shared/api/useMonitorRead'
import { MonitoringLinks } from '@/shared/components/MonitoringLinks'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { containerSourceURL, readContainerSources } from './api'
import { ContainerInventory } from './ContainerInventory'
import { engineLabel } from './labels'
import './styles.css'

type Props = { base: string; project: string; admin: boolean; filters: string; commitFilters: (filters: string) => string }

export default function ContainerMonitorPage(props: Props) {
  return <Workspace key={props.base} {...props} />
}

function Workspace({ base, project, admin, filters, commitFilters }: Props) {
  const [anchor, setAnchor] = useState({ connector: '', after: '' })
  const query = new URLSearchParams(filters)
  const connector = query.get('connector') ?? ''
  const engine = query.get('engine') ?? ''
  // A specific engine implies a selected source, so the selector can still list other connectors.
  const connectorFilter = engine ? '' : connector
  const batch = anchor.connector === connectorFilter ? anchor.after : ''
  const sourceQuery = new URLSearchParams()
  if (connectorFilter) sourceQuery.set('connector', connectorFilter)
  if (batch) sourceQuery.set('after', batch)
  const sourceList = useMonitorRead(base + '/container-monitor/sources?' + sourceQuery, readContainerSources, 30_000)
  const sources = sourceList?.data?.items ?? []
  const first = sources.at(0)
  const selected = connector && engine ? connector + '/' + engine : first ? first.connector + '/' + first.engine : ''
  const [activeConnector, activeEngine] = selected.split('/')
  const path = activeConnector && activeEngine ? containerSourceURL(base, activeConnector, activeEngine) : ''
  const operationQuery = new URLSearchParams()
  if (activeConnector || connector) operationQuery.set('connector', activeConnector || connector)
  const activeSource = sources.find((source) => source.connector === activeConnector && source.engine === activeEngine)
  if (activeSource) operationQuery.set('runtime', activeSource.runtime)
  const next = sourceList?.data?.next
  const pathQuery = new URLSearchParams()
  for (const name of ['compose_project', 'q', 'state', 'uid']) {
    const value = query.get(name)
    if (value) pathQuery.set(name, value)
  }
  const update = (fields: Record<string, string>) => {
    const updated = new URLSearchParams(filters)
    for (const [key, value] of Object.entries(fields)) {
      if (value) updated.set(key, value)
      else updated.delete(key)
    }
    commitFilters(updated.toString())
  }
  return <div className="container-monitor-workspace">
    <MonitoringLinks project={project} current="container-monitor" />
    <div className="container-monitor-toolbar">
      <label>{translate('container_monitor.source')}<select value={selected} disabled={sources.length === 0} onChange={(event) => {
        const [connector, engine] = event.target.value.split('/')
        update({ connector, engine, compose_project: '', q: '', state: '', uid: '' })
      }}>
        {!selected ? <option value="">{translate('container_monitor.no_source')}</option> : null}
        {selected && !sources.some((source) => source.connector + '/' + source.engine === selected)
          ? <option value={selected}>{selected}</option> : null}
        {sources.map((source) => <option key={source.connector + '/' + source.engine} value={source.connector + '/' + source.engine}>
          {source.connector} · {engineLabel(source)}
        </option>)}
      </select></label>
      {next ? <button type="button" onClick={() => setAnchor({ connector: connectorFilter, after: next })}>{translate('ui.next_page')}</button> : null}
      {batch ? <button type="button" onClick={() => setAnchor({ connector: connectorFilter, after: '' })}>{translate('ui.back_to_first_page')}</button> : null}
      {connectorFilter ? <button type="button" onClick={() => update({ connector: '', engine: '', uid: '' })}>{translate('pod.all_connectors')}</button> : null}
      <a href={workspaceHref(project, 'container-operations', operationQuery.toString())}>{translate('container_operations.title')}</a>
    </div>
    {sourceList?.failed ? <p role="alert">{requestErrorMessage(sourceList.error)}</p> : null}
    {!sourceList ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {sourceList?.data && !path ? <p className="container-monitor-panel">{translate('container_monitor.no_source')}</p> : null}
    {path && !(sourceList?.error instanceof ConsoleRequestError && [401, 403].includes(sourceList.error.status)) ?
      <ContainerInventory key={path + '?' + pathQuery} path={path} query={pathQuery.toString()} admin={admin}
        window={query.get('window') ?? ''} update={update} /> : null}
  </div>
}
