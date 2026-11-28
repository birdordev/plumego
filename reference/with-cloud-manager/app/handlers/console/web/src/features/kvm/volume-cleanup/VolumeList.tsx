import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { PagedResults } from '../../../shared/collection/PagedResults'
import { listVolumes } from './api'
import { statuses, type RetainedVolume } from './schema'

type Props = {
  target: string; signal: AbortSignal; back: () => void; refresh: () => void; select: (volume: RetainedVolume) => void
}

export default function VolumeList({ target, signal, back, refresh, select }: Props) {
  return <>
    <div className="row-actions">
      <button type="button" onClick={back}>{translate('ui.return_virtual_machine')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_save_volume')}</button>
    </div>
    <PagedResults target={target} signal={signal} read={listVolumes}>{(items) => items.length === 0
      ? <p role="status">{translate('ui.no_volumes_or_clean_up_records_are_kept')}</p>
      : <ConsoleTable columns={[translate('ui.place_id'), translate('ui.host_at_the_site'), translate('ui.start_volume'), translate('ui.status')]} rows={items.map((volume) => ({
        key: volume.placement_id,
        cells: [<button type="button" onClick={() => select(volume)}>{volume.placement_id}</button>,
          volume.host, volume.boot_volume, volume.latest_status ? statuses[volume.latest_status] : translate('ui.reserved')],
      }))} />}</PagedResults>
  </>
}
