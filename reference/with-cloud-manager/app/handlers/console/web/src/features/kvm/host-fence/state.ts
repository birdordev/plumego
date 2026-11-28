import { translate } from '../../../shared/i18n/runtime'
import type { Project } from '../../session/store'
import type { HostDetail } from '../schema'
import type { HostAction } from './api'
import type { FenceHistory, WorkPage } from './schema'

export const labels = {
  request: translate('ui.request_host_fencing'), confirm: translate('ui.confirm_out_of_band_fencing'), 'request-rejoin': translate('ui.request_for_re_entry'),
  'approve-rejoin': translate('ui.grant_re_entry'), 'reject-rejoin': translate('ui.deny_re_entry'), drain: translate('ui.stop_new_placement'), resume: translate('ui.restore_new_placement'),
} satisfies Record<HostAction, string>

export const descriptions = {
  request: translate('ui.the_request_immediately_advances_the_agent_generation_and_stops_n'),
  confirm: translate('ui.verify_the_host_identity_on_site_and_confirm_that_the_source_host'),
  'request-rejoin': translate('ui.provide_the_on_site_evidence_and_the_new_project_agent_s_service'),
  'approve-rejoin': translate('ui.approval_binds_the_requested_agent_advances_the_generation_and_ke'),
  'reject-rejoin': translate('ui.the_host_will_return_to_isolation_and_will_be_able_to_continue_to'),
  drain: translate('ui.reception_of_new_placements_is_discontinued_and_existing_virtual'),
  resume: translate('ui.restore_new_placements_the_new_agent_will_not_be_eligible_for_pla'),
} satisfies Record<HostAction, string>

export function sameFenceSnapshot(host: HostDetail, work: WorkPage) {
  return host.id === work.host && host.uuid === work.host_uuid && host.revision === work.host_revision &&
    host.generation === work.host_generation && (host.fence_state ?? '') === work.fence_state
}

export function availableFenceActions({ host, events }: FenceHistory, role: Project['role'], principal?: string): HostAction[] {
  const state = host.fence_state ?? ''
  if (role === 'admin') {
    if (state === '') return ['request', host.draining ? 'resume' : 'drain']
    if (state === 'fenced') return ['request-rejoin']
  }
  if (role !== 'approver' || !principal) return []
  const latest = events.find((event) => event.revision === host.revision && event.generation === host.generation)
  if (!latest || latest.actor === principal) return []
  if (state === 'pending' && latest.action === 'request') return ['confirm']
  if (state === 'rejoin_pending' && latest.action === 'request-rejoin') return ['approve-rejoin', 'reject-rejoin']
  return []
}
