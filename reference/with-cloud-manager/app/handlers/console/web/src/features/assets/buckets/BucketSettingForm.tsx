import { translate } from '../../../shared/i18n/runtime'
import { bucketVersioningLabels } from '../../../shared/display/bucket-settings'
import { OperationForm } from '../../operations/forms/OperationForm'

type BucketVersioning = keyof typeof bucketVersioningLabels

export type BucketWriteTarget = {
  url: string
  account: string
  id: string
  revision: number
}

export function VersioningChangeForm({ mutation, current, stamp }:
  { mutation: BucketWriteTarget; current: BucketVersioning; stamp: number }) {
  const target = current === 'enabled' ? 'suspended' : 'enabled'
  const action = current === 'enabled' ? translate('ui.pause') : current === 'suspended' ? translate('ui.restore') : translate('ui.enabled')
  return <OperationForm stamp={stamp} target={mutation.url} revision={mutation.revision} submitLabel={translate('ui.applications') + action + translate('ui.version_control')}
    payload={() => ({ account: mutation.account, asset_id: mutation.id, current_state: current, target_state: target })}>
    <p>{translate('ui.change_to')}{bucketVersioningLabels[target]}{translate('ui.subject_to_independent_approval')}</p>
    <p className="hint">{target === 'suspended'
      ? translate('ui.the_suspension_changes_the_behaviour_of_the_version_written_by_th')
      : translate('ui.upon_opening_multiple_versions_of_subsequent_objects_may_incur_ad')}</p>
  </OperationForm>
}


export function EncryptionEnableForm({ mutation, stamp }: { mutation: BucketWriteTarget; stamp: number }) {
  return <OperationForm stamp={stamp} target={mutation.url} revision={mutation.revision} submitLabel={translate('ui.request_to_enable_default_encryption')}
    payload={() => ({ account: mutation.account, asset_id: mutation.id })}>
    <p>{translate('ui.enables_the_default_aes256_encryption_for_vendor_hosting_which_re')}</p>
    <p className="hint">{translate('ui.default_encryption_for_subsequent_upload_the_encryption_status_of')}</p>
  </OperationForm>
}
