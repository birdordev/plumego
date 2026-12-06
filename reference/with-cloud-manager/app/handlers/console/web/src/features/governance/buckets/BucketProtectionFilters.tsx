import { translate } from '@/shared/i18n/runtime'
import { CollectionFilters } from '@/shared/collection/CollectionFilters'
import { SelectField } from '@/shared/components/SelectField'

const findings = [
  ['', translate('ui.all_object_drums')],
  ['inventory_unavailable', translate('ui.asset_inventory_pending_confirmation')],
  ['encryption_unconfigured', translate('ui.no_default_encryption_configured')],
  ['versioning_inactive', translate('ui.version_control_not_enabled')],
  ['public_access_block_incomplete', translate('ui.bucket_public_access_block_incomplete')],
  ['public_access_block_needs_observation', translate('ui.bucket_public_access_block_needs_observation')],
  ['acl_public', translate('ui.bucket_acl_public')],
  ['encryption_needs_observation', translate('ui.default_encryption_to_be_observed')],
  ['versioning_needs_observation', translate('ui.version_control_to_be_observed')],
  ['acl_needs_observation', translate('ui.bucket_acl_needs_observation')],
  ['replication_not_active', translate('ui.bucket_protection_replication_not_active')],
  ['replication_needs_observation', translate('ui.bucket_protection_replication_needs_observation')],
  ['lifecycle_expiration_configured', translate('ui.bucket_protection_lifecycle_expiration_configured')],
  ['lifecycle_needs_observation', translate('ui.bucket_protection_lifecycle_needs_observation')],
  ['retention_unconfigured', translate('ui.bucket_retention_unconfigured')],
  ['retention_incomplete', translate('ui.bucket_protection_retention_flagged')],
  ['retention_pending_lock', translate('ui.bucket_retention_bucket_pending')],
  ['retention_needs_observation', translate('ui.bucket_protection_retention_needs_observation')],
] as const

export function BucketProtectionFilters({ filters, apply }: { filters: string; apply: (input: string) => void }) {
  return <CollectionFilters values={filters} onApply={apply}>{(values) => <>
    <SelectField label={translate('ui.cloud_provider')} name="provider" initialValue={values.get('provider')}
      options={[[ '', translate('ui.all_manufacturers') ], ['tencent-cvm', translate('ui.quest_clouds_cos')], ['alibaba-ecs', translate('ui.aliyun_oss')], ['huawei-ecs', translate('ui.obs')]]} />
    <label>{translate('ui.account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={128} /></label>
    <label>{translate('ui.actual_geographical_area')}<input name="location" defaultValue={values.get('location') ?? ''} maxLength={63} /></label>
    <SelectField label={translate('ui.concerns')} name="finding" initialValue={values.get('finding')} options={findings} />
    <label>{translate('ui.effective_observation_window_sec')}<input name="window_seconds" type="number" min={60} max={604800}
      defaultValue={values.get('window_seconds') ?? 86400} required /></label>
  </>}</CollectionFilters>
}
