import { translate } from '../../../../shared/i18n/runtime'
import type { DetailField } from '../../../../shared/components/DetailFields'
import type { OperationDetail } from '../schema'

export function workloadFields(op: OperationDetail): DetailField[] {
  const restart = op.workload_restart_intent
  if (restart) return [
    [translate('ui.task_load'), restart.kind + ' / ' + restart.namespace + ' / ' + restart.name],
    [translate('ui.task_load_uid'), restart.uid],
    [translate('kubernetes.restart.generation'), restart.generation],
    [translate('ui.number_of_expectations'), restart.replicas],
  ]
  const intent = op.workload_scale_intent
  if (!intent) return []
  return [
    [translate('ui.task_load'), intent.kind + ' / ' + intent.namespace + ' / ' + intent.name],
    [translate('ui.task_load_uid'), intent.uid],
    [translate('ui.original_expected_copy'), intent.current_replicas],
    [translate('ui.copy_of_target'), intent.replicas],
  ]
}
