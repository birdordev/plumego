import { useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { useResourceRead } from '@/shared/api/useResourceRead'
import { ConsoleTable } from '@/shared/components/ConsoleTable'
import { dateText } from '@/shared/display/monitoring-values'
import { translate } from '@/shared/i18n/runtime'
import { workspaceHref } from '@/shared/navigation/workspace-link'
import { readContainerSources, type ContainerSource } from './api'
import { engineLabel, sourceStatus } from './labels'

type Scope = { base: string; project: string; connector: string; runtime: ContainerSource['runtime'] }

export function ContainerSourceLinks(props: Scope) {
  const [after, setAfter] = useState('')
  const query = new URLSearchParams({ connector: props.connector })
  if (after) query.set('after', after)
  const path = props.base + '/container-monitor/sources?' + query
  return <>
    <SourceList key={path} {...props} path={path} next={setAfter} />
    {after ? <button type="button" onClick={() => setAfter('')}>{translate('ui.back_to_first_page')}</button> : null}
  </>
}

function SourceList({ path, project, connector, runtime, next }: Scope & { path: string; next: (cursor: string) => void }) {
  const result = useResourceRead(path, readContainerSources)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_21bd738e')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  const { items, next: cursor } = result.data
  const sources = items.filter((source) => source.runtime === runtime && source.connector === connector)
  return <>
    {sources.length ? <ConsoleTable columns={[translate('container_monitor.source'), translate('ui.status'), translate('ui.local_last_snapshot')]}
      rows={sources.map((source) => ({
        key: source.engine,
        cells: [
          <a href={workspaceHref(project, 'container-monitor', new URLSearchParams({ connector, engine: source.engine }).toString())}>
            {engineLabel(source)}
          </a>,
          sourceStatus[source.status],
          source.observed_at ? dateText(source.observed_at) : undefined,
        ],
      }))} /> : <p role="status">{translate('container_monitor.no_source')}</p>}
    {cursor ? <button type="button" onClick={() => next(cursor)}>{translate('ui.next_page')}</button> : null}
  </>
}
