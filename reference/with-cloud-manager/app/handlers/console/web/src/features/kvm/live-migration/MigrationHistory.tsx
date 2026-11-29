import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { timestamp } from '../../../shared/display/time'
import { listMigrations } from './api'
import type { MigrationContext } from './open'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { canRequest, isActive, statuses } from './state'

type Props = {
  context: MigrationContext; signal: AbortSignal; refresh: () => void; start: () => void; select: (id: string) => void
}

export default function MigrationHistory({ context: { vm, target, role, backToVM }, signal, refresh, start, select }: Props) {
  return <>
    <p>{translate('ui.migration_virtual_machine_reference', vm.id)}</p>
    <div className="row-actions">
      <button type="button" onClick={backToVM}>{translate('ui.return_virtual_machine')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_migration_record')}</button>
    </div>
    <PagedResults target={target} signal={signal} read={listMigrations}>{(items, first) => <>
      {first && canRequest(role, vm) && !items.some((item) => isActive(item.status)) &&
        <p><button type="button" className="primary" onClick={start}>{translate('ui.request_for_real_time_migration')}</button></p>}
      {items.length === 0 ? <p role="status">{translate('ui.no_real_time_migration_records_are_available')}</p> :
        <ConsoleTable columns={[translate('ui.move_id'), translate('ui.host'), translate('ui.target_host'), translate('ui.status'), translate('ui.timing_of_application')]} rows={items.map((item) => ({
          key: item.migration_id,
          cells: [<button type="button" onClick={() => select(item.migration_id)}>{item.migration_id}</button>,
            item.source_host, item.target_host, statuses[item.status], timestamp(item.requested_at)],
        }))} />}
    </>}</PagedResults>
  </>
}
