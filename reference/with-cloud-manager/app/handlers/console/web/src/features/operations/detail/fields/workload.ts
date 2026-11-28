import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function workloadScaleFields(op: OperationDetail): DetailField[] {
  const intent = op.workload_scale_intent
  if (!intent) return []
  return [
    [translate('ui.task_load'), intent.kind + ' / ' + intent.namespace + ' / ' + intent.name],
    [translate('ui.task_load_uid'), intent.uid],
    [translate('ui.original_expected_copy'), intent.current_replicas],
    [translate('ui.copy_of_target'), intent.replicas],
  ]
}
