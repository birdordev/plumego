import { translate } from '@/shared/i18n/runtime'
import { bucketVersioningLabels } from '@/shared/display/bucket-settings'
import { OperationForm } from '@/features/operations/forms/OperationForm'

type BucketVersioning = keyof typeof bucketVersioningLabels

export type BucketWriteTarget = {
  url: string
  account: string
  id: string
  revision: number
  provider: string
}

export function VersioningChangeForm({ mutation, current, stamp }:
  { mutation: BucketWriteTarget; current: BucketVersioning; stamp: number }) {
  const target = current === 'enabled' ? 'suspended' : 'enabled'
  const submitLabel = current === 'enabled' ? translate('ui.request_suspend_bucket_versioning')
    : current === 'suspended' ? translate('ui.request_resume_bucket_versioning') : translate('ui.request_enable_bucket_versioning')
  return <OperationForm stamp={stamp} target={mutation.url} revision={mutation.revision} submitLabel={submitLabel}
    payload={() => ({ account: mutation.account, asset_id: mutation.id, current_state: current, target_state: target })}>
    <p>{translate('ui.bucket_versioning_change_requires_approval', bucketVersioningLabels[target])}</p>
    <p className="hint">{translate('ui.bucket_replication_versioning_guard')}</p>
    {target === 'suspended' && <p className="hint">{translate('ui.bucket_retention_versioning_guard')}</p>}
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

export function PublicAccessBlockEnableForm({ mutation, current, stamp }:
  { mutation: BucketWriteTarget; current: 'disabled' | 'partial'; stamp: number }) {
  return <OperationForm stamp={stamp} target={mutation.url} revision={mutation.revision}
    submitLabel={translate('ui.request_enable_bucket_public_access_block')}
    payload={() => ({ account: mutation.account, asset_id: mutation.id, current_state: current })}>
    <p>{translate('ui.bucket_public_access_block_enable_hint')}</p>
  </OperationForm>
}
