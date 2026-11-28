import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function volumeOperationFields(operation: OperationDetail): DetailField[] {
  const creation = operation.volume_creation_intent
  if (creation) return [
    [translate('ui.name'), creation.name], [translate('ui.availability_zone'), creation.zone], [translate('ui.cloud_disk_type'), creation.disk_type],
    [translate('ui.capacity'), `${creation.size_gib} GiB`], [translate('ui.encryption_request'), creation.encrypted ? translate('ui.yes_c9e9a062') : translate('ui.use_account_default_policy')],
  ]
  const release = operation.volume_release_intent
  if (release) return [
    [translate('ui.name'), release.name || translate('ui.unnamed')], [translate('ui.original_capacity'), `${release.size_gib} GiB`], [translate('ui.ownership_revision'), String(release.ownership_revision)],
  ]
  const change = operation.volume_resize_intent
  if (!change) return []
  return [
    [translate('ui.original_capacity'), `${change.current_gib} GiB`],
    [translate('ui.target_capacity'), `${change.target_gib} GiB`],
    [translate('ui.ownership_revision'), String(change.ownership_revision)],
  ]
}
