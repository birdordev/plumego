import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function snapshotOperationFields(op: OperationDetail): DetailField[] {
  const fields: DetailField[] = [];
  if (op.snapshot_restore_intent) {
    const info = op.snapshot_restore_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.sourceshot_type'), `${info.snapshot_id} / ${info.snapshot_class}`],
      [translate('ui.source_attribution_version'), `${info.source_volume_id} / ${info.source_volume_revision}`], [translate('ui.new_cloud_disk_name'), info.name],
      [translate('ui.available_disk'), `${info.zone} / ${info.disk_type}`], [translate('ui.capacity'), `${info.size_gib} GiB`],
      [translate('ui.source_snapshot_encryption'), info.encrypted ? translate('ui.yes_b5141d3d') : translate('ui.yes')], [translate('ui.fee_method'), translate('ui.as_required')]);
  }
  if (op.snapshot_intent) {
    const { name, volume_id, volume_revision, allow_attached, class: snapshotClass } = op.snapshot_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.snapshot_name'), name],
      [translate('ui.source_attribution_version'), `${volume_id} / ${volume_revision}`]);
    if (["delete-snapshot", "rollback-snapshot"].includes(op.action)) fields.push([translate('ui.scratch_category'), snapshotClass]);
    else fields.push([translate('ui.allows_the_use_of_the_source_volume_in_mount'), allow_attached ? translate('ui.yes_a_breakdown_of_consistency') : translate('ui.yes')]);
  }
  return fields;
}
