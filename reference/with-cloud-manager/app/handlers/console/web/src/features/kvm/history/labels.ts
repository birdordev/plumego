import { translate } from '../../../shared/i18n/runtime'

const labels = new Map(Object.entries({
  vm_submit: translate('kvm.history.create_requested'),
  vm_approve: translate('kvm.history.create_approved'),
  vm_reject: translate('kvm.history.create_rejected'),
  vm_stage: translate('kvm.history.stage_dispatched'),
  vm_staged: translate('ui.start_volume_is_ready'),
  vm_define: translate('kvm.history.define_dispatched'),
  vm_defined: translate('ui.defined'),
  vm_start: translate('kvm.history.start_dispatched'),
  vm_power_on: translate('kvm.history.start_dispatched'),
  vm_running: translate('ui.running'),
  vm_start_request: translate('kvm.start.request'),
  vm_start_approve: translate('kvm.history.start_approved'),
  vm_start_reject: translate('kvm.history.start_rejected'),
  vm_shutdown_request: translate('ui.request_for_graceful_shutdown'),
  vm_shutdown_approve: translate('kvm.history.shutdown_approved'),
  vm_shutdown_reject: translate('kvm.history.shutdown_rejected'),
  vm_shutdown: translate('kvm.history.shutdown_dispatched'),
  vm_restart_request: translate('kvm.restart.request'),
  vm_restart_approve: translate('kvm.restart.approved'),
  vm_restart_reject: translate('kvm.restart.rejected'),
  vm_restart_shutdown: translate('kvm.restart.shutdown_dispatched'),
  vm_restart_stopped: translate('kvm.restart.shutdown_observed'),
  vm_restart_stop_only: translate('kvm.restart.stop_only'),
  vm_restart_start: translate('kvm.restart.start_dispatched'),
  vm_restart_complete: translate('kvm.restart.complete'),
  vm_stopped: translate('ui.closed'),
  vm_retire_request: translate('ui.application_for_decommissioning'),
  vm_retire_approve: translate('kvm.history.retire_approved'),
  vm_retire_reject: translate('kvm.history.retire_rejected'),
  vm_undefine: translate('kvm.history.undefine_dispatched'),
  vm_retired: translate('ui.retired'),
  vm_cold_handoff: translate('kvm.history.cold_handoff'),
  vm_live_migrated: translate('kvm.history.live_migrated'),
  vm_recovered: translate('kvm.history.recovered'),
}))

export function vmHistoryAction(action: string) {
  return labels.get(action) ?? action
}
