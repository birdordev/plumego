import { translate } from '../../../shared/i18n/runtime'
import type { Project } from '../../session/store'
import type { VMAction } from '../api'

export function availableActions(role: Project['role'], state: string): readonly VMAction[] {
  if (state === 'running' && (role === 'operator' || role === 'admin')) return ['shutdown', 'restart']
  if (state === 'stopped' && role === 'admin') return ['start', 'retirement']
  if (state === 'stopped' && role === 'operator') return ['start']
  if (role !== 'approver') return []
  switch (state) {
    case 'awaiting_approval':
    case 'shutdown_requested':
    case 'start_requested':
    case 'restart_requested':
    case 'retire_requested': return ['approve', 'reject']
    case 'queued':
    case 'shutdown_queued':
    case 'start_queued':
    case 'restart_queued':
    case 'restart_start_queued':
    case 'retire_queued': return ['reject']
    default: return []
  }
}

export const actionLabels = {
  shutdown: translate('ui.request_for_graceful_shutdown'),
  start: translate('kvm.start.request'),
  restart: translate('kvm.restart.request'),
  retirement: translate('ui.application_for_decommissioning'),
  approve: translate('ui.applications_granted'),
  reject: translate('ui.rejected_application'),
}

export function actionDescription(action: VMAction, state: string) {
  if (action === 'shutdown') return translate('ui.after_independent_approval_the_host_agent_sends_an_acpi_shutdown')
  if (action === 'start') return translate('kvm.start.description')
  if (action === 'restart') return translate('kvm.restart.description')
  if (action === 'retirement') return translate('ui.after_independent_approval_the_host_agent_removes_the_powered_off')
  if (action === 'approve') return translate('ui.upon_approval_the_host_agent_may_receive_the_corresponding_task_f')
  if (state === 'restart_start_queued') return translate('kvm.restart.cancel_start')
  return state.endsWith('_queued') || state === 'queued' ? translate('ui.when_rejected_the_agent_will_not_be_able_to_take_up_the_queued_ta') : translate('ui.when_rejected_the_application_will_be_closed')
}
