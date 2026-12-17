import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { consoleLocale, translate, translateRich } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { diagnosticSource, loadDiagnostics, type DiagnosticEvent, type DiagnosticSource } from './api'
import { connectionStatuses, diagnosticCode, diagnosticContext, diagnosticSources, diagnosticState } from './labels'

const dateFormat = new Intl.DateTimeFormat(consoleLocale, { dateStyle: 'medium', timeStyle: 'medium' })

export type DiagnosticScope =
  | { kind: 'archive'; id: string }
  | { kind: 'certificate'; id: string }
  | { kind: 'protection'; id: string }
  | { kind: 'website'; id: string }
  | { kind: 'host'; id: string; name: string }

const scopeParams = {
  archive: 'archive_resource', protection: 'protection_schedule', host: 'host_resource', website: 'traffic_site', certificate: 'certificate_source',
}

export function DiagnosticTimeline({ target, project, connector, scope, clearScope }: {
  target: string; project: string; connector: string; scope?: DiagnosticScope; clearScope: () => void
}) {
  const [window, selectWindow] = useState('24h')
  const [source, selectSource] = useState<DiagnosticSource | ''>('')
  const [after, setAfter] = useState('')
  const [revision, refresh] = useState(0)
  const query = new URLSearchParams({ window })
  if (source) query.set('source', source)
  if (scope) query.set(scopeParams[scope.kind], scope.id)
  if (after) query.set('after', after)
  const sources = diagnosticSource.options.filter((item) =>
    !scope || item === scope.kind || item === 'alert' || (scope.kind === 'host' && item === 'operation'))
  return <section aria-label={translate('diagnostics.title')}>
    <h3>{translate('diagnostics.title')}</h3>
    <div className="row-actions">
      <label>{translate('diagnostics.window')}
        <select value={window} onChange={(event) => { selectWindow(event.target.value); setAfter('') }}>
          <option value="1h">{translate('diagnostics.one_hour')}</option>
          <option value="24h">{translate('diagnostics.one_day')}</option>
          <option value="7d">{translate('diagnostics.seven_days')}</option>
        </select>
      </label>
      <label>{translate('diagnostics.source')}
        <select value={source} onChange={(event) => {
          selectSource(diagnosticSource.safeParse(event.target.value).data ?? '')
          setAfter('')
        }}>
          <option value="">{translate('ui.all')}</option>
          {sources.map((item) => <option key={item} value={item}>{diagnosticSources[item]}</option>)}
        </select>
      </label>
      {scope ? <>
        {scope.kind === 'host'
          ? <span>{translateRich('diagnostics.host_resource', <bdi title={scope.id}>{scope.name}</bdi>)}</span>
          : <span>{scope.kind === 'certificate' ? translate('certificates.source') :
            scope.kind === 'website' ? translate('traffic.site') : diagnosticSources[scope.kind]} <bdi>{scope.id}</bdi></span>}
        <button type="button" onClick={clearScope}>{translate('diagnostics.all_connector_events')}</button>
      </> : null}
      <button type="button" onClick={() => { setAfter(''); refresh((value) => value + 1) }}>{translate('ui.refresh_list')}</button>
      {after ? <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button> : null}
    </div>
    <TimelinePage key={revision} url={target + '/diagnostics?' + query} project={project}
      connector={connector} next={setAfter} />
  </section>
}

function TimelinePage({ url, project, connector, next }: {
  url: string; project: string; connector: string; next: (cursor: string) => void
}) {
  const result = useResourceRead(url, loadDiagnostics)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: cursor, as_of, connector_status } = result.data
  return <>
    <p>{translate('diagnostics.as_of', dateFormat.format(new Date(as_of)), connectionStatuses[connector_status])}</p>
    <ConsoleTable columns={[translate('diagnostics.time'), translate('diagnostics.source'), translate('diagnostics.subject'),
      translate('diagnostics.context'), translate('diagnostics.event'), translate('ui.status')]}
      rows={items.map((event) => {
        const href = diagnosticHref(event, project, connector)
        return { key: JSON.stringify([event.at, event.source, event.id]), cells: [
          <time dateTime={event.at}>{dateFormat.format(new Date(event.at))}</time>,
          diagnosticSources[event.source],
          href ? <a href={href}><bdi>{event.subject}</bdi></a> : <bdi>{event.subject}</bdi>,
          diagnosticContext(event) || undefined, diagnosticCode(event), diagnosticState(event) || undefined,
        ] }
      })} />
    {cursor ? <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button> : null}
  </>
}

function diagnosticHref(event: DiagnosticEvent, project: string, connector: string) {
  switch (event.source) {
    case 'container':
      return workspaceHref(project, 'container-monitor', new URLSearchParams({ connector, engine: event.context, uid: event.subject }).toString())
    case 'pod': {
      const [cluster, namespace] = event.context.split('/')
      if (!cluster || !namespace) return
      return workspaceHref(project, 'pod-monitor', new URLSearchParams({ connector, cluster, namespace, uid: event.subject }).toString())
    }
    case 'operation':
      return workspaceHref(project, 'local-runtime', new URLSearchParams({ connector, operation: event.subject }).toString())
    case 'certificate':
      return workspaceHref(project, 'local-runtime', new URLSearchParams({ connector, certificate_source: event.subject }).toString())
    case 'website':
      return workspaceHref(project, 'local-runtime', new URLSearchParams({ connector, traffic_site: event.subject }).toString())
    case 'alert':
      return workspaceHref(project, 'alerts', new URLSearchParams({ rule: event.context, status: 'all' }).toString())
  }
}
