import { translate } from '../../../shared/i18n/runtime'
import { formText } from '../../../shared/detail/form-values'
import { openDetail } from '../../../shared/detail/store'
import { OperationForm } from '../../operations/forms/OperationForm'
import { projectURL } from '../../session/project'
import type { Asset } from '../types'

const namePattern = '[a-zA-Z][a-zA-Z0-9_\\-]{1,59}'
const stoppedImageSources: Partial<Record<string, string>> = { 'tencent-cvm': 'STOPPED', 'alibaba-ecs': 'Stopped', 'huawei-ecs': 'SHUTOFF' }
const deletableImageStates: Partial<Record<string, string>> = { 'tencent-cvm': 'NORMAL', 'alibaba-ecs': 'Available', 'huawei-ecs': 'active' }

export function canCreateImage(asset: Asset) {
  return asset.kind === 'instance' && asset.inventory_state === 'observed' && asset.ownership_revision > 0 &&
    Object.hasOwn(stoppedImageSources, asset.provider) && stoppedImageSources[asset.provider] === asset.status
}

export function canDeleteImage(asset: Asset) {
  return asset.kind === 'image' && asset.inventory_state === 'observed' && asset.ownership_revision > 0 &&
    deletableImageStates[asset.provider] === asset.status && Object.hasOwn(deletableImageStates, asset.provider)
}

export function showImageCreation(asset: Asset) {
  const target = projectURL() + '/images'
  openDetail(translate('ui.production_of_system_disk_images'), (stamp) => <>
    <p>{asset.account} / {asset.region} · {asset.id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p className="hint">{translate('ui.keep_the_source_instance_shut_down_independent_approval_is_requir')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_image_production_applications')}
      payload={(data) => ({ account: asset.account, region: asset.region, instance_id: asset.id, name: formText(data, 'name').trim() })}>
      <label>{translate('ui.image_name')}<input name="name" required maxLength={60} pattern={namePattern} /></label>
    </OperationForm>
  </>)
}

export function showImageCopy(asset: Asset) {
  const target = projectURL() + '/images/copy'
  const needsTargetAccount = asset.provider === 'huawei-ecs'
  openDetail(translate('ui.application_for_cross_geographical_reproduction_images'), (stamp) => <>
    <p>{asset.account} / {asset.region} · {asset.id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p className="hint">{translate('ui.both_the_target_account_and_the_source_image_must_be_part_of_the')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submission_of_application_for_image_reproduction')}
      payload={(data) => {
        const region = formText(data, 'destination_region').trim()
        if (region === asset.region) throw new Error(translate('ui.select_a_geographic_area_different_from_the_source_image'))
        return { account: asset.account, region: asset.region, asset_id: asset.id, name: formText(data, 'name').trim(),
          destination_region: region, destination_account: needsTargetAccount ? formText(data, 'destination_account').trim() : asset.account }
      }}>
      <label>{translate('ui.destination_image_name')}<input name="name" required maxLength={60} pattern={namePattern} /></label>
      <label>{translate('ui.target_geographical_area')}<input name="destination_region" required maxLength={40} /></label>
      {needsTargetAccount ? <label>{translate('ui.target_cloud_account')}<input name="destination_account" required maxLength={128} /></label> : null}
    </OperationForm>
  </>)
}

export function showImageDeletion(asset: Asset) {
  const target = projectURL() + '/images/delete'
  openDetail(translate('ui.request_to_delete_your_own_image'), (stamp) => <>
    <p>{asset.name || asset.id}</p><p>{asset.account} / {asset.region} · {asset.id}{(' ' + translate('ui.attribution_version') + ' ')}{asset.ownership_revision}</p>
    <p className="hint">{translate('ui.after_deletion_this_image_cannot_be_used_to_create_instances_inde')}</p>
    <OperationForm stamp={stamp} target={target} revision={asset.ownership_revision} submitLabel={translate('ui.submit_image_removal_application')}
      payload={() => ({ account: asset.account, region: asset.region, asset_id: asset.id })} />
  </>)
}
