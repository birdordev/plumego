import { translate } from '../../../../shared/i18n/runtime'
import { DetailFields } from '../../../../shared/components/DetailFields'
import { timestamp } from '../../../../shared/display/time'
import type { Reclaim } from './schema'

const states = {
  requested: translate('ui.pending_approval'), approved: translate('ui.wait_for_station_to_collect'), rejected: translate('ui.rejected'), claimed: translate('ui.waiting_for_site_returns'),
  verified: translate('ui.certificate_verified_awaiting_transfer_of_attribution'), consumed: translate('ui.certificates_have_been_consumed'),
} satisfies Record<Reclaim['state'], string>

const recoveryStates = { requested: translate('ui.pending_approval'), rejected: translate('ui.rejected'), verified: translate('ui.authenticated') } as const

export function ReclaimStatus({ reclaim }: { reclaim: Reclaim }) {
  const { recovery } = reclaim
  return <>
    {reclaim.state === 'verified' && reclaim.credential_stale ?
      <p role="status">{translate('ui.bare_metal_reclaim_credential_changed')}</p> : null}
    {reclaim.evidence_stale ? <p role="status">{translate('ui.bare_metal_reclaim_offline_interrupted')}</p> : null}
    <DetailFields fields={[
      [translate('ui.recycle_id'), reclaim.id], [translate('ui.recovery_status'), states[reclaim.state]], [translate('ui.ownership_revision'), reclaim.ownership_revision],
      [translate('ui.cleanup_of_service_mains'), reclaim.sanitizer_id], [translate('ui.applicant'), reclaim.requester_id], [translate('ui.approver'), reclaim.reviewer_id],
      [translate('ui.timing_of_application'), timestamp(reclaim.requested_at)], [translate('ui.clean_up_of_evidence_sha_256'), reclaim.evidence_sha256],
    ]} />
    {recovery ? <section aria-label={translate('ui.reinstatement_of_the_evidence_in_the_application')}>
      <h3>{translate('ui.request_for_reinstatement')}</h3>
      <DetailFields fields={[
        [translate('ui.restore_id'), recovery.id], [translate('ui.restore_status'), recoveryStates[recovery.state]], [translate('ui.recovery_of_applicants'), recovery.requester_id],
        [translate('ui.reinstatement_of_approving_officer'), recovery.reviewer_id], [translate('ui.fencing_evidence_sha_256'), recovery.isolation_sha256],
        [translate('ui.clean_up_certificate_sha_256'), recovery.evidence_sha256],
      ]} />
    </section> : null}
  </>
}
