import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const volumeStates: Partial<Record<string, string[]>> = {
  'tencent-cvm': ['UNATTACHED', 'ATTACHED'], 'alibaba-ecs': ['Available', 'In_use'], 'huawei-ecs': ['available', 'in-use'],
}
const deletableStates: Partial<Record<string, string>> = { 'tencent-cvm': 'NORMAL', 'alibaba-ecs': 'accomplished', 'huawei-ecs': 'available' }
const deletableClasses: Partial<Record<string, string[]>> = {
  'tencent-cvm': ['private_snapshot'], 'alibaba-ecs': ['standard', 'flash', 'archive'], 'huawei-ecs': ['standard', 'flash'],
}

export const diskNamePattern = '[a-zA-Z][a-zA-Z0-9_\\-]{1,63}'

export function canCreateSnapshot(asset: Asset) {
  return asset.kind === 'volume' && asset.inventory_state === 'observed' && asset.ownership_revision > 0 &&
    volumeStates[asset.provider]?.includes(asset.status)
}

export function canDeleteSnapshot(asset: Asset) {
  return asset.kind === 'snapshot' && asset.parent_id && asset.inventory_state === 'observed' && asset.ownership_revision > 0 &&
    deletableStates[asset.provider] === asset.status &&
    deletableClasses[asset.provider]?.includes(asset.snapshot?.class?.toLowerCase() ?? '')
}

export function showSnapshotCreation(asset: Asset) {
  const target = projectURL() + '/snapshots'
  openDetail(translate('ui.create_a_cloud_screenshot'), (stamp) => <>
    <p>{asset.account} / {asset.region} · {asset.id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p className="hint">{translate('ui.independent_approval_is_required_attached_volumes_support_crash_c')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_snapshot_application')}
      payload={(data) => ({ account: asset.account, region: asset.region, volume_id: asset.id,
        name: formText(data, 'name').trim(), allow_attached: data.has('allow_attached') })}>
      <label>{translate('ui.snapshot_name')}<input name="name" required maxLength={64} pattern={diskNamePattern} /></label>
      <label><input type="checkbox" name="allow_attached" />{translate('ui.allows_the_creation_of_a_crash_consistent_snapshot_when_the_disk')}</label>
    </OperationForm>
  </>)
}

export function showSnapshotDeletion(asset: Asset) {
  const target = projectURL() + '/snapshots/delete'
  openDetail(translate('ui.request_to_delete_the_cloud_screenshot'), (stamp) => <>
    <p>{asset.account} / {asset.region} · {asset.name || asset.id} · {asset.id}</p>
    <p>{(translate('ui.source_volume') + ' ')}{asset.parent_id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision} · {asset.snapshot?.class ?? '—'}</p>
    <p className="hint">{translate('ui.after_deletion_this_snapshot_can_no_longer_restore_data_independe')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_a_request_for_deletion')}
      payload={() => ({ account: asset.account, region: asset.region, asset_id: asset.id, volume_id: asset.parent_id })} />
  </>)
}
