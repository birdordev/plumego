import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DatabaseProtectionFilters } from './DatabaseProtectionFilters'
import { DatabaseProtectionResults, type DatabaseAssetLink } from './DatabaseProtectionResults'
import { readDatabaseProtection } from './api'

type Props = { base: string; filters: string; commitFilters: (filters: string) => string; assetLink: DatabaseAssetLink }

export default function DatabaseProtectionPage(props: Props) {
  return <ProjectDatabaseProtection key={JSON.stringify([props.base, props.filters])} {...props} />
}

function ProjectDatabaseProtection({ base, filters, commitFilters, assetLink }: Props) {
  const [cursors, setCursors] = useState([''])
  const [revision, setRevision] = useState(0)
  const after = cursors[cursors.length - 1]
  const params = new URLSearchParams(filters)
  if (after) params.set('after', after)
  const target = base + '/governance/database-protection?' + params

  function reset() {
    setCursors([''])
    setRevision((value) => value + 1)
  }
  return <div className="collection-page">
    <DatabaseProtectionFilters filters={filters} apply={(input) => { if (commitFilters(input) === filters) reset() }} />
    <p className="hint">{translate('ui.the_finding_filter_affects_details_only_recovery_windows_come_fro')}</p>
    <div className="row-actions"><button type="button" onClick={reset}>{translate('ui.update_report')}</button></div>
    <ProtectionPage key={target + '#' + revision} target={target} assetLink={assetLink}
      previous={after ? () => setCursors((current) => current.slice(0, -1)) : undefined}
      advance={(next) => setCursors((current) => [...current, next])} />
  </div>
}

function ProtectionPage({ target, previous, advance, assetLink }: {
  target: string; previous?: () => void; advance: (next: string) => void; assetLink: DatabaseAssetLink
}) {
  const result = useResourceRead(target, readDatabaseProtection)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_database_restoration_security')}</p>
  const next = result.state === 'ready' ? result.data.next : undefined
  return <>
    {result.state === 'ready'
      ? <DatabaseProtectionResults report={result.data} assetLink={assetLink} />
      : <p role="alert">{requestErrorMessage(result.error)}</p>}
    {(previous || next) && <div className="row-actions">
      {previous && <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>}
      {next && <button type="button" onClick={() => advance(next)}>{translate('ui.next_page')}</button>}
    </div>}
  </>
}
