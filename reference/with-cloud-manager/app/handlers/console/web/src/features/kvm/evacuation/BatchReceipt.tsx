import { translate } from '../../../shared/i18n/runtime'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'
import { statuses } from '../cold-migration/schema'
import { readBatch } from './api'

export default function BatchReceipt({ target, signal, back, backLabel, refresh, openVM }: {
  target: string; signal: AbortSignal; back: () => void; backLabel: string; refresh: () => void; openVM: (vm: string, id: string) => void
}) {
  const result = useResourceRead(target, readBatch, signal)
  const batch = result.state === 'ready' ? result.data : undefined
  return <>
    <div className="row-actions">
      <button type="button" onClick={back}>{backLabel}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_batch_reply')}</button>
    </div>
    {result.state === 'loading' && <p role="status">{translate('ui.reading_evacuation_batch')}</p>}
    {result.state === 'error' && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {batch && <>
      <DetailFields fields={[
        [translate('ui.batch_id'), batch.batch_id], [translate('ui.host'), batch.source_host], [translate('ui.host_version'), batch.host_revision],
        [translate('ui.fencing_generation'), batch.source_fence_generation], [translate('ui.applicant'), batch.requester], [translate('ui.time_of_admissibility'), timestamp(batch.requested_at)],
      ]} />
      <h3>{translate('ui.relocation_of_members')}</h3>
      <ol className="evacuation-list">{batch.items.map((item) => <li key={item.migration_id}>
        <DetailFields fields={[
          [translate('ui.virtual_machine'), item.vm_id], [translate('ui.move_id'), item.migration_id], [translate('ui.status_of_approval'), statuses[item.status]], [translate('ui.target_host'), item.target_host],
          [translate('ui.source_cleanup'), item.status === 'approved' ? item.cleanup_at ? translate('ui.confirmed') : translate('ui.to_be_confirmed_on_site') : undefined],
        ]} />
        <button type="button" onClick={() => openVM(item.vm_id, item.migration_id)} aria-label={(translate('ui.view_migration_reply') + ' ') + item.vm_id}>{translate('ui.view_migration_reply')}</button>
      </li>)}</ol>
    </>}
  </>
}
