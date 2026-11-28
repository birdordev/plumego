import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { timestamp } from '../../../shared/display/time'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { listCleanups } from './api'
import { isActive, statuses, type Cleanup, type RetainedVolume } from './schema'

type Props = {
  target: string; signal: AbortSignal; volume?: RetainedVolume; back: () => void; backLabel: string
  refresh: () => void; select: (item: Cleanup) => void; start?: () => void
}

export default function CleanupList({ target, signal, volume, back, backLabel, refresh, select, start }: Props) {
  return <>
    {volume && <DetailFields fields={[
      [translate('ui.place_id'), volume.placement_id], [translate('ui.host_at_the_site'), volume.host], [translate('ui.start_volume'), volume.boot_volume],
      [translate('ui.storage_pool'), volume.storage_pool], [translate('ui.shared_pool'), volume.shared_storage_pool_id],
    ]} />}
    <div className="row-actions">
      <button type="button" onClick={back}>{backLabel}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_cleanup_record')}</button>
    </div>
    <PagedResults target={target} signal={signal} read={listCleanups}>{(items, first) => <>
      {first && start && !items.some((job) => job.status === 'completed' || isActive(job.status)) &&
        <p><button type="button" className="primary" onClick={start}>{translate('ui.request_for_clean_up')}</button></p>}
      {items.length === 0 ? <p role="status">{volume ? translate('ui.no_clean_up_records_are_available') : translate('ui.there_is_no_ongoing_clean_up_of_retention_volumes')}</p>
        : <ConsoleTable columns={[translate('ui.clear_id'), translate('ui.place_id'), translate('ui.status'), translate('ui.timing_of_application')]} rows={items.map((job) => ({
          key: job.placement_id + '/' + job.cleanup_id,
          cells: [<button type="button" onClick={() => select(job)}>{job.cleanup_id}</button>,
            job.placement_id, statuses[job.status], timestamp(job.requested_at)],
        }))} />}
    </>}</PagedResults>
  </>
}
