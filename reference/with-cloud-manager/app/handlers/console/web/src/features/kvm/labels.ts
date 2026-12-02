import { translate } from '../../shared/i18n/runtime'
import type { HostSummary } from './schema'

export const placementPolicyLabels = {
  affinity: translate('ui.kvm_placement_affinity'),
  'anti-affinity': translate('ui.kvm_placement_anti_affinity'),
}

const vmStates = new Map(Object.entries({
  awaiting_approval: translate('ui.create_pending_approval'), rejected: translate('ui.create_rejected'), queued: translate('ui.create_queued'), staging: translate('ui.preparing_start_up_rolls'),
  staged: translate('ui.start_volume_is_ready'), defining: translate('ui.defined'),
  defined: translate('ui.to_be_started'), starting: translate('ui.starting'), running: translate('ui.running'), shutdown_requested: translate('ui.off_line_pending_approval'),
  shutdown_queued: translate('ui.shutdown_lined_up'), stopping: translate('ui.shutting_down'), stopped: translate('ui.closed'),
  start_requested: translate('kvm.start.pending_review'), start_queued: translate('kvm.start.queued'), powering_on: translate('ui.starting'),
  retire_requested: translate('ui.retired_pending_approval'),
  retire_queued: translate('ui.retired_in_line'), undefining: translate('ui.retired_ec36d638'), retired: translate('ui.retired'),
}))

export function vmStatus(state: string) {
  return vmStates.get(state) ?? state
}

export function hostStatus(host: HostSummary) {
  switch (host.fence_state) {
    case 'pending': return translate('ui.isolation_pending_confirmation')
    case 'fenced': return translate('ui.isolated')
    case 'rejoin_pending': return translate('ui.re_entry_pending_approval')
    default:
      if (host.draining) return translate('ui.stop_receiving_new_placements')
      return host.reported_at ? translate('ui.reported_capacity') : translate('ui.to_be_reported')
  }
}
