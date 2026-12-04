import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { readInventoryFreshness, siteFreshnessScope } from './api'
import { FreshnessFilters } from './FreshnessFilters'
import { FreshnessResults } from './FreshnessResults'

type Props = { base: string; filters: string; commitFilters: (filters: string) => string }

export default function InventoryFreshnessPage(props: Props) {
  return <ProjectFreshness key={JSON.stringify([props.base, props.filters])} {...props} />
}

function ProjectFreshness({ base, filters, commitFilters }: Props) {
  const [cursors, setCursors] = useState([''])
  const [revision, setRevision] = useState(0)
  function showFirstPage() {
    setCursors([''])
    setRevision((current) => current + 1)
  }
  const after = cursors[cursors.length - 1]
  const params = new URLSearchParams(filters)
  if (after) params.set('after', after)
  const target = base + '/governance/inventory-freshness?' + params
  return <>
    <FreshnessFilters filters={filters} apply={(input) => {
      if (commitFilters(input) === filters) showFirstPage()
    }} />
    <p className="hint">{params.get('scope') === siteFreshnessScope
      ? translate('ui.site_inventory_scope_help')
      : translate('ui.counts_enabled_full_inventory_schedules_the_status_filter_affects')}</p>
    <div className="row-actions"><button type="button" onClick={showFirstPage}>{translate('ui.refresh_inventory_status')}</button></div>
    <FreshnessPage key={target + '#' + revision} target={target}
      previous={after ? () => setCursors((current) => current.slice(0, -1)) : undefined}
      advance={(next) => setCursors((current) => [...current, next])} />
  </>
}

function FreshnessPage({ target, previous, advance }: { target: string; previous?: () => void; advance: (next: string) => void }) {
  const result = useResourceRead(target, readInventoryFreshness)
  const report = result.state === 'ready' ? result.data : undefined
  const next = report?.next
  return <>
    {result.state === 'loading' && <p role="status">{translate('ui.loading_inventory_status')}</p>}
    {result.state === 'error' && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {report && <FreshnessResults report={report} />}
    {(previous || next) && <div className="row-actions">
      {previous && <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>}
      {next && <button type="button" onClick={() => advance(next)}>{translate('ui.next_page')}</button>}
    </div>}
  </>
}
