import { translate } from '../../../shared/i18n/runtime'
import { useState, type ReactNode } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ProtectionFilters } from './ProtectionFilters'

export type ProtectionPageProps = { base: string; filters: string; commitFilters: (filters: string) => string }
type Props<Report> = ProtectionPageProps & {
  path: string
  findings: readonly (readonly [string, string])[]
  hint: string
  loading: string
  read: (target: string, signal: AbortSignal) => Promise<Report>
  render: (report: Report) => ReactNode
}

export function ProtectionReportPage<Report extends { next?: string }>(props: Props<Report>) {
  return <ProjectProtection key={JSON.stringify([props.base, props.filters])} {...props} />
}

function ProjectProtection<Report extends { next?: string }>({ base, filters, commitFilters, path, findings, hint, loading, read, render }: Props<Report>) {
  const [cursors, setCursors] = useState([''])
  const [revision, setRevision] = useState(0)
  const after = cursors[cursors.length - 1]
  const params = new URLSearchParams(filters)
  if (after) params.set('after', after)
  const target = base + '/governance/' + path + '?' + params

  function reset() {
    setCursors([''])
    setRevision((value) => value + 1)
  }
  return <div className="collection-page">
    <ProtectionFilters findings={findings} filters={filters} apply={(input) => { if (commitFilters(input) === filters) reset() }} />
    <p className="hint">{hint}</p>
    <div className="row-actions"><button type="button" onClick={reset}>{translate('ui.update_report')}</button></div>
    <ProtectionPage key={target + '#' + revision} target={target} read={read} render={render} loading={loading}
      previous={after ? () => setCursors((current) => current.slice(0, -1)) : undefined}
      advance={(next) => setCursors((current) => [...current, next])} />
  </div>
}

function ProtectionPage<Report extends { next?: string }>({ target, previous, advance, read, render, loading }: {
  target: string; previous?: () => void; advance: (next: string) => void
} & Pick<Props<Report>, 'read' | 'render' | 'loading'>) {
  const result = useResourceRead(target, read)
  if (result.state === 'loading') return <p role="status">{loading}</p>
  const next = result.state === 'ready' ? result.data.next : undefined
  return <>
    {result.state === 'ready'
      ? render(result.data)
      : <p role="alert">{requestErrorMessage(result.error)}</p>}
    {(previous || next) && <div className="row-actions">
      {previous && <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>}
      {next && <button type="button" onClick={() => advance(next)}>{translate('ui.next_page')}</button>}
    </div>}
  </>
}
