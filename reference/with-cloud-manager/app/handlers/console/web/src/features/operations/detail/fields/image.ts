import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function imageOperationFields(op: OperationDetail): DetailField[] {
  const fields: DetailField[] = [];
  if (op.image_copy_intent) {
    const info = op.image_copy_intent;
    fields.push([translate('ui.source_account_geographical'), `${info.account} / ${info.region}`], [translate('ui.source_image_attributed_version'), `${info.asset_id} / ${info.source_revision}`],
      [translate('ui.target_account_geographical'), `${info.destination_account} / ${info.destination_region}`], [translate('ui.destination_image_name'), info.name]);
  }
  if (op.image_creation_intent) {
    const { name, instance_id, instance_revision } = op.image_creation_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.image_name'), name],
      [translate('ui.source_instance_attribution_version'), `${instance_id} / ${instance_revision}`]);
  }
  if (op.image_deletion_intent) {
    const { name, ownership_revision } = op.image_deletion_intent;
    fields.push([translate('ui.account_geographical'), `${op.account} / ${op.region}`], [translate('ui.image_name'), name], [translate('ui.ownership_revision'), ownership_revision]);
  }
  return fields;
}
