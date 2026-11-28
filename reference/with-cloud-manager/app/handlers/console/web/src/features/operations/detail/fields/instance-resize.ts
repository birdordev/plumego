import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function instanceResizeFields(operation: OperationDetail): DetailField[] {
  const change = operation.instance_resize_intent
  if (!change) return []
  return [
    [translate('ui.current_specification'), change.current_type], [translate('ui.objective_specification'), change.target_type],
    [translate('ui.it_s_agreed_to_start_automatically_by_the_manufacturer'), change.accept_auto_start ? translate('ui.yes_b5141d3d') : translate('ui.yes')],
    [translate('ui.instances_attributed_to_version'), change.ownership_revision.toString()],
  ]
}
