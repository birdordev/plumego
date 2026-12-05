import { translate } from '@/shared/i18n/runtime'
import type { DetailField } from '@/shared/components/DetailFields'
import type { OperationDetail } from '../schema'
import { nodeDrainFields } from './node-drain'

export function workloadFields(op: OperationDetail): DetailField[] {
  const cron = op.cronjob_suspension_intent
  if (cron) return [
    [translate('ui.task_load'), 'CronJob / ' + cron.namespace + ' / ' + cron.name],
    [translate('ui.task_load_uid'), cron.uid],
    [translate('kubernetes.restart.generation'), cron.generation],
    [translate('kubernetes.cronjobs.suspension'), cron.suspended
      ? translate('kubernetes.cronjobs.pause') : translate('kubernetes.cronjobs.resume')],
    [translate('kubernetes.cronjobs.approval_impact'), cron.suspended
      ? translate('kubernetes.cronjobs.pause_hint') : translate('kubernetes.cronjobs.resume_hint')],
  ]
  if (op.node_drain_intent) return nodeDrainFields(op.node_drain_intent)
  const node = op.node_scheduling_intent
  if (node) return [
    [translate('kubernetes.nodes.name'), node.name + ' / ' + node.uid],
    [translate('kubernetes.nodes.scheduling'), node.unschedulable
      ? translate('kubernetes.nodes.unschedulable') : translate('kubernetes.nodes.schedulable')],
  ]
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
