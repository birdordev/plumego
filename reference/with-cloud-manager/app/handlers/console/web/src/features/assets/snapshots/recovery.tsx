import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'
import { diskNamePattern } from './actions'

export const restoreDiskTypes: Partial<Record<string, string[]>> = {
  'tencent-cvm': ['CLOUD_PREMIUM', 'CLOUD_SSD', 'CLOUD_BSSD'],
  'alibaba-ecs': ['cloud_essd', 'cloud_ssd', 'cloud_efficiency'],
  'huawei-ecs': ['GPSSD', 'SSD', 'SAS'],
}

export function showSnapshotRollback(asset: Asset) {
  const target = projectURL() + '/snapshots/rollback'
  openDetail(translate('ui.request_to_roll_back_the_clouds'), (stamp) => <>
    <p>{asset.account} / {asset.region}{(' ' + translate('ui.quickshots') + ' ')}{asset.id}{(' ' + translate('ui.original_volume') + ' ')}{asset.parent_id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p className="hint">{translate('ui.rollback_overwrites_all_writes_to_the_original_disk_since_the_sna')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_roll_back_requests')}
      payload={(data) => ({ account: asset.account, region: asset.region, asset_id: asset.id, volume_id: asset.parent_id,
        confirm_overwrite: data.has('confirm_overwrite') })}>
      <label><input type="checkbox" name="confirm_overwrite" required />{translate('ui.confirm_the_data_overwhelming_the_original_cloud_disk')}</label>
    </OperationForm>
  </>)
}

export function showSnapshotRestore(asset: Asset) {
  const target = projectURL() + '/snapshots/restore'
  const minimum = Math.max(10, asset.snapshot?.size_gib || 0)
  openDetail(translate('ui.back_from_the_snapshot_to_the_new_disk'), (stamp) => <>
    <p>{asset.account} / {asset.region}{(' ' + translate('ui.quickshots') + ' ')}{asset.id}{(' ' + translate('ui.sources') + ' ')}{asset.parent_id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p className="hint">{translate('ui.restoring_creates_a_separate_pay_as_you_go_data_disk_independent')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_reinstatement')}
      payload={(data) => ({
        account: asset.account, region: asset.region, asset_id: asset.id, volume_id: asset.parent_id,
        name: formText(data, 'name').trim(), zone: formText(data, 'zone').trim(), disk_type: formText(data, 'disk_type'),
        size_gib: Number(data.get('size_gib')), encrypted: data.has('encrypted'),
      })}>
      <label>{translate('ui.new_cloud_disk_name')}<input name="name" required maxLength={64} pattern={diskNamePattern} /></label>
      <label>{translate('ui.target_available_area')}<input name="zone" required maxLength={64} /></label>
      <label>{translate('ui.capacity_gib')}<input name="size_gib" type="number" min={minimum} max={32768} defaultValue={minimum} required /></label>
      <label>{translate('ui.target_disk_type')}<select name="disk_type" required defaultValue="">
        <option value="">{translate('ui.select_the_disc_type')}</option>
        {restoreDiskTypes[asset.provider]?.map((type) => <option key={type}>{type}</option>)}
      </select></label>
      <label><input type="checkbox" name="encrypted" />{translate('ui.source_snapshot_encrypted')}</label>
    </OperationForm>
  </>)
}
