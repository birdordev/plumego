import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import type { VMDetail } from '../schema'
import { listTargets, requestMigration } from './api'
import { PagedResults } from '../../../shared/collection/PagedResults'
import type { Target } from './schema'

type Props = {
  target: string; vm: VMDetail; stamp: number; signal: AbortSignal
  back: () => void; refresh: () => void; onSaved: (id: string) => void
}

export default function MigrationRequest({ target, vm, stamp, signal, back, refresh, onSaved }: Props) {
  const [selected, setSelected] = useState<{ host: Target; id: string }>()
  const { busy, run } = useDetailAction(stamp)
  if (selected) {
    return <>
      <DetailFields fields={[
        [translate('ui.virtual_machine'), vm.id], [translate('ui.host_at_the_site'), vm.host], [translate('ui.target_host'), selected.host.id], [translate('ui.shared_storage_pool'), vm.shared_storage_pool_id],
      ]} />
      <p>{translate('ui.available_capacity_is_checked_again_at_approval_the_host_agent_ve')}</p>
      <div className="row-actions">
        <button type="button" className="primary" disabled={busy} onClick={() => void run(
          () => requestMigration(target, selected.id, selected.host.id, vm.revision, signal),
          (receipt) => onSaved(receipt.migration_id),
        )}>{translate('ui.confirming_a_real_time_migration_request')}</button>
        <button type="button" autoFocus disabled={busy} onClick={() => { setSelected(undefined); setDetailNotice(stamp) }}>{translate('ui.re_select_target')}</button>
        <button type="button" disabled={busy} onClick={back}>{translate('ui.return_migration_log')}</button>
      </div>
    </>
  }
  return <>
    <p>{translate('ui.select_the_host_for_the_same_site_the_network_and_the_shared_stor')}</p>
    <div className="row-actions">
      <button type="button" onClick={back}>{translate('ui.return_migration_log')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_candidate_host')}</button>
    </div>
    <PagedResults target={target} signal={signal} read={listTargets}>{(items) => items.length === 0
      ? <p role="status">{translate('ui.currently_there_is_no_alternative_host')}</p>
      : <ConsoleTable columns={[translate('ui.candidate_host'), translate('ui.fault_fields')]} rows={items.map((host) => ({
        key: host.id,
        cells: [<button type="button" onClick={() => setSelected({ host, id: crypto.randomUUID() })}>{host.id}</button>, host.failure_domain],
      }))} />}</PagedResults>
  </>
}
