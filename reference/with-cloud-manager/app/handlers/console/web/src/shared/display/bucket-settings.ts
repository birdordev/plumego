import { translate } from '../i18n/runtime'
export const bucketVersioningLabels = { disabled: translate('ui.unopened'), enabled: translate('ui.enabled_8a4ef3e4'), suspended: translate('ui.paused') } as const
export const bucketEncryptionLabels = { unconfigured: translate('ui.no_default_encryption_configured'), aes256: 'AES256', sm4: 'SM4', kms: 'SSE-KMS' } as const
