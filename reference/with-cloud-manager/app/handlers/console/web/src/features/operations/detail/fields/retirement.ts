import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function retirementFields(operation: OperationDetail): DetailField[] {
  const intent = operation.instance_retirement_intent
  if (!intent) return []
  return [
    [translate('ui.system_disc_to_check_id'), intent.system_disk_id],
    [translate('ui.system_disk_version'), intent.disk_ownership_revision],
  ]
}
