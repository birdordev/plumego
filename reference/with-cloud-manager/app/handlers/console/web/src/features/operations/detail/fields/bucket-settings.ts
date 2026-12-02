import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import { bucketEncryptionLabels, bucketPublicAccessBlockLabels, bucketVersioningLabels } from '../../../../shared/display/bucket-settings'
import type { OperationDetail } from '../schema'

export function bucketSettingFields(operation: OperationDetail): DetailField[] {
  const block = operation.bucket_public_access_block_intent
  if (block) return [[translate('ui.area_of_the_barrel'), block.location],
    [translate('ui.bucket_public_access_block_current'), bucketPublicAccessBlockLabels[block.current_state]],
    [translate('ui.bucket_public_access_block_target'), bucketPublicAccessBlockLabels[block.target_state]]]
  const encryption = operation.bucket_encryption_intent
  if (encryption) return [[translate('ui.area_of_the_barrel'), encryption.location],
    [translate('ui.current_default_encryption'), bucketEncryptionLabels[encryption.current_state]],
    [translate('ui.destination_default_encryption'), bucketEncryptionLabels[encryption.target_state]]]
  const change = operation.bucket_versioning_intent
  if (!change) return []
  return [[translate('ui.area_of_the_barrel'), change.location],
    [translate('ui.current_version_control'), bucketVersioningLabels[change.current_state]],
    [translate('ui.target_version_control'), bucketVersioningLabels[change.target_state]]]
}
