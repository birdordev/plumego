import { translate } from '../../../shared/i18n/runtime'
import type { ListAssetActions } from '../row-action'
import { canCreateImage, canDeleteImage, showImageCopy, showImageCreation, showImageDeletion } from './actions'

export const imageCreationActions: ListAssetActions = (asset, { canExecute }) => canExecute && canCreateImage(asset)
  ? [{ label: translate('ui.production_of_system_disk_images'), run: () => showImageCreation(asset) }]
  : []

export const imageActions: ListAssetActions = (asset, { canExecute }) => canExecute && canDeleteImage(asset)
  ? [{ label: translate('ui.request_to_copy_images'), run: () => showImageCopy(asset) }, { label: translate('ui.application_to_delete_image'), run: () => showImageDeletion(asset) }]
  : []
