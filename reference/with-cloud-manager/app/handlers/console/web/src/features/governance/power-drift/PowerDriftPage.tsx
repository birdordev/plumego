import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { translate } from '../../../shared/i18n/runtime'
import { readPowerDrift } from './api'
import { PowerDriftResults, type InstanceAssetLink } from './PowerDriftResults'

type Props = { base: string; filters: string; commitFilters: (filters: string) => string; assetLink: InstanceAssetLink }

export default function PowerDriftPage(props: Props) {
  return <ProjectPowerDrift key={JSON.stringify([props.base, props.filters])} {...props} />
}

function ProjectPowerDrift({ base, filters, commitFilters, assetLink }: Props) {
  const [cursors, setCursors] = useState([''])
  const [revision, setRevision] = useState(0)
  const cursor = cursors[cursors.length - 1]
  const params = new URLSearchParams(filters)
  if (cursor) params.set('cursor', cursor)
  const target = base + '/assets/instances/power-drift?' + params
  function reset() {
    setCursors([''])
    setRevision((current) => current + 1)
  }
  return <div className="collection-page">
    <CollectionFilters values={filters} onApply={(input) => { if (commitFilters(input) === filters) reset() }}>
      {(values) => <>
        <label>{translate('ui.account')}<input name="account" maxLength={256} defaultValue={values.get('account') ?? ''} /></label>
        <label>{translate('ui.region')}<input name="region" maxLength={256} defaultValue={values.get('region') ?? ''} /></label>
      </>}
    </CollectionFilters>
    <div className="row-actions"><button type="button" onClick={reset}>{translate('ui.update_report')}</button></div>
    <DriftResults key={target + '#' + revision} target={target} assetLink={assetLink}
      previous={cursor ? () => setCursors((current) => current.slice(0, -1)) : undefined}
      advance={(next) => setCursors((current) => [...current, next])} />
  </div>
}

function DriftResults({ target, assetLink, previous, advance }: {
  target: string; assetLink: InstanceAssetLink; previous?: () => void; advance: (next: string) => void
}) {
  const result = useResourceRead(target, readPowerDrift)
  if (result.state === 'loading') return <p role="status">{translate('ui.loading_page')}</p>
  const next = result.state === 'ready' ? result.data.next : undefined
  return <>
    {result.state === 'ready'
      ? <PowerDriftResults items={result.data.items} assetLink={assetLink} />
      : <p role="alert">{requestErrorMessage(result.error)}</p>}
    {(previous || next) && <div className="row-actions">
      {previous && <button type="button" onClick={previous}>{translate('ui.previous_page')}</button>}
      {next && <button type="button" onClick={() => advance(next)}>{translate('ui.next_page')}</button>}
    </div>}
  </>
}
