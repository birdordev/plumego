import { translate } from '../../../shared/i18n/runtime'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { listColdMigrations, readEligibility } from './api'
import type { Context } from './open'
import { statuses, type Eligibility } from './schema'

type Props = {
  context: Context; signal: AbortSignal; refresh: () => void; select: (id: string) => void
  start?: (source: Exclude<Eligibility, { mode: 'unavailable' }>) => void; pending?: () => void; draftError?: string
}

export default function MigrationHistory({ context, signal, refresh, select, start, pending, draftError }: Props) {
  const result = useResourceRead(context.target, readEligibility, signal)
  const source = result.state === 'ready' ? result.data : undefined
  return <>
    <div className="row-actions">
      <button type="button" onClick={context.backToVM}>{translate('ui.return_virtual_machine')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_migration_record')}</button>
      {pending && <button type="button" className="primary" onClick={pending}>{translate('ui.reinstatement_of_original_relocation_request')}</button>}
    </div>
    {draftError && <p role="alert">{draftError}</p>}
    {result.state === 'error' && <p role="alert">{requestErrorMessage(result.error)}</p>}
    <PagedResults target={context.target} signal={signal} read={listColdMigrations}>{(items, first) => <>
      {first && start && source && source.mode !== 'unavailable' && !items.some((item) => item.status === 'pending') &&
        <p><button type="button" className="primary" onClick={() => start(source)}>
          {source.mode === 'cold' ? translate('ui.request_for_cold_migration') : translate('ui.request_for_a_single_plane_evacuation')}
        </button></p>}
      {start && source?.mode === 'unavailable' && <p>{translate('ui.the_current_source_state_does_not_yet_meet_the_conditions_for_col')}</p>}
      {items.length === 0 ? <p role="status">{translate('ui.there_are_no_migration_records')}</p> : <ConsoleTable
        columns={[translate('ui.move_id'), translate('ui.type'), translate('ui.host'), translate('ui.target_host'), translate('ui.status'), translate('ui.timing_of_application')]}
        rows={items.map((item) => ({ key: item.migration_id, cells: [
          <button type="button" onClick={() => select(item.migration_id)}>{item.migration_id}</button>,
          item.source_fence_generation ? translate('ui.fault_evacuation') : translate('ui.cold_migration'), item.source_host, item.target_host,
          statuses[item.status], timestamp(item.requested_at),
        ] }))} />}
    </>}</PagedResults>
  </>
}
