import { translate } from '../i18n/runtime'
export const bucketVersioningLabels = { disabled: translate('ui.unopened'), enabled: translate('ui.enabled_8a4ef3e4'), suspended: translate('ui.paused') } as const
export const bucketEncryptionLabels = { unconfigured: translate('ui.no_default_encryption_configured'), aes256: 'AES256', sm4: 'SM4', kms: 'SSE-KMS' } as const
export const bucketPublicAccessBlockLabels = {
  enabled: translate('ui.bucket_public_access_block_enabled'),
  partial: translate('ui.bucket_public_access_block_partial'),
  disabled: translate('ui.bucket_public_access_block_disabled'),
}

export const bucketACLLabels = {
  no_public_grant: translate('ui.bucket_acl_no_public_grant'),
  public_read: translate('ui.bucket_acl_read_grant'),
  public_write: translate('ui.bucket_acl_write_grant'),
  public_admin: translate('ui.bucket_acl_admin_grant'),
} as const

export const bucketReplicationLabels = {
  unconfigured: translate('ui.bucket_replication_unconfigured'),
  inactive: translate('ui.bucket_replication_inactive'),
  active: translate('ui.bucket_replication_active'),
  transitioning: translate('ui.bucket_replication_transitioning'),
} as const

export const bucketLifecycleLabels = {
  unconfigured: translate('ui.bucket_lifecycle_unconfigured'),
  inactive: translate('ui.bucket_lifecycle_inactive'),
  active: translate('ui.bucket_lifecycle_active'),
} as const

export const bucketRetentionLabels = {
  unconfigured: translate('ui.bucket_retention_unconfigured'),
  object_lock: translate('ui.bucket_retention_object_lock'),
  bucket_in_progress: translate('ui.bucket_retention_bucket_pending'),
  bucket_locked: translate('ui.bucket_retention_bucket_locked'),
} as const
