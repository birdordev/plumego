import { formatNumber } from '../../../shared/display/number'
import { translate } from '../../../shared/i18n/runtime'
import { z } from 'zod'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { request } from '../../session/client'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const releasePreviewSchema = z.object({
  asset_id: z.string(),
  name: z.string(),
  size_gib: z.number().int().positive(),
  ownership_revision: z.number().int().positive(),
  data_disk: z.boolean(),
  attached_or_unavailable: z.boolean(),
  known_snapshots: z.boolean(),
  active_change: z.boolean(),
})

function readReleasePreview(target: string, signal: AbortSignal) {
  return request(target, { signal }, releasePreviewSchema)
}

export function showVolumeRelease(asset: Asset) {
  const base = projectURL() + '/volumes'
  openDetail(translate('ui.a_cloud_release_preview'), (stamp, signal) => <VolumeReleaseForm asset={asset} base={base} stamp={stamp} signal={signal} />)
}

function VolumeReleaseForm({ asset, base, stamp, signal }:
  { asset: Asset; base: string; stamp: number; signal: AbortSignal }) {
  const query = new URLSearchParams({ account: asset.account, region: asset.region, asset_id: asset.id })
  const preview = useResourceRead(base + '/release-preview?' + query, readReleasePreview, signal)
  if (preview.state === 'loading') return <p role="status">{translate('ui.reconciling_cloud_drive_attribution_and_dependency')}</p>
  if (preview.state === 'error') return <p role="alert">{requestErrorMessage(preview.error)}</p>
  const info = preview.data
  if (info.asset_id !== asset.id) return <p role="alert">{translate('ui.the_returning_cloud_disc_is_not_consistent_with_the_chosen_resour')}</p>
  const blockers = [
    !info.data_disk && translate('ui.needs_an_inventoryed_disk'),
    info.attached_or_unavailable && translate('ui.the_cloud_disk_is_mounted_or_not_released_in_its_current_state'),
    info.known_snapshots && translate('ui.there_s_still_a_connection_snapshot_on_the_cloud'),
    info.active_change && translate('ui.existence_of_a_console_active_operation'),
  ].filter(Boolean)
  return <>
    <p>{asset.account} / {asset.region} · {asset.id}</p>
    <p>{translate('ui.volume_release_reference', info.name || translate('ui.unnamed'), formatNumber(info.size_gib), info.ownership_revision)}</p>
    {blockers.length ? <ul aria-label={translate('ui.release_block')}>
      {blockers.map((blocker) => <li key={String(blocker)}>{blocker}</li>)}
    </ul> : <>
      <p className="hint">{translate('ui.data_remaining_on_the_disk_may_be_unrecoverable_after_release_bac')}</p>
      <OperationForm stamp={stamp} target={base + '/release'} revision={info.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_release')}
        payload={(data) => {
          const confirm_asset_id = formText(data, 'confirm_asset_id')
          if (confirm_asset_id !== asset.id) throw new Error(translate('ui.please_enter_a_full_cloud_id_to_confirm_release'))
          return { account: asset.account, region: asset.region, asset_id: asset.id, size_gib: info.size_gib, confirm_asset_id }
        }}>
        <label>{translate('ui.confirm_cloud_disc_id')}<input name="confirm_asset_id" autoComplete="off" maxLength={128} required /></label>
      </OperationForm>
    </>}
  </>
}
