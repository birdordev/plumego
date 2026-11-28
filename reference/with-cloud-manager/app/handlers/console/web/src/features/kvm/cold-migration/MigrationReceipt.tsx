import { translate } from '../../../shared/i18n/runtime'
import { useCallback, useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { timestamp } from '../../../shared/display/time'
import { sessionSnapshot } from '../../session/store'
import { readPlacement, releasePlacement } from '../provisioning/api'
import { readColdReceipt, reviewColdMigration } from './api'
import type { ReceiptContext } from './open'
import { statuses, type Receipt } from './schema'

type Props = { context: ReceiptContext; id: string; stamp: number; signal: AbortSignal; back: () => void; backLabel: string; refresh: () => void }

export default function MigrationReceipt({ context, id, stamp, signal, back, backLabel, refresh }: Props) {
  const read = useCallback(async (target: string, requestSignal: AbortSignal) => {
    const receipt = await readColdReceipt(target, requestSignal)
    const placementPath = context.sitePath + '/placements/' + encodeURIComponent(receipt.target_placement_id)
    return { receipt, placement: await readPlacement(placementPath, requestSignal), placementPath }
  }, [context.sitePath])
  const result = useResourceRead(context.target + '/cold-migrations/' + encodeURIComponent(id), read, signal)
  const [saved, setSaved] = useState<Receipt>()
  const [decision, setDecision] = useState<'approve' | 'reject'>()
  const { busy, run } = useDetailAction(stamp)

  function choose(next?: typeof decision) {
    setDetailNotice(stamp)
    setDecision(next)
  }
  const toolbar = <div className="row-actions">
    <button type="button" onClick={back} disabled={busy}>{backLabel}</button>
    <button type="button" onClick={refresh} disabled={busy}>{translate('ui.refresh_migration_notifications')}</button>
  </div>
  if (result.state !== 'ready') return <>
    {toolbar}
    {result.state === 'error' ? <p role="alert">{requestErrorMessage(result.error)}</p> : <p role="status">{translate('ui.checking_target_presets')}</p>}
  </>
  const { placement, placementPath } = result.data
  const item = saved ?? result.data.receipt
  const principal = sessionSnapshot()?.profile.principal
  const canReview = context.role === 'approver' && principal && principal !== item.requester && item.status === 'pending'
  const canRelease = context.role === 'admin' && principal === item.requester && item.status === 'rejected' &&
    !item.automatic_placement && placement.state === 'held'
  return <>
    {!decision && toolbar}
    <DetailFields fields={[
      [translate('ui.move_id'), item.migration_id], [translate('ui.status'), statuses[item.status]], [translate('ui.virtual_machine'), item.vm_id],
      [translate('ui.host'), item.source_host], [translate('ui.source_placement'), item.source_placement_id], [translate('ui.fencing_generation'), item.source_fence_generation],
      [translate('ui.target_host'), item.target_host], [translate('ui.target_placement'), item.target_placement_id], [translate('ui.pre_set_due'), timestamp(placement.expires_at)],
      [translate('ui.source_vm_version'), item.vm_revision], [translate('ui.backup_image'), item.image_id], [translate('ui.request_a_valid_backup_reply'), item.require_verified_backup ? translate('ui.yes_b5141d3d') : translate('ui.yes')],
      [translate('ui.on_site_evidence_sha_256'), item.evidence_sha256], [translate('ui.applicant'), item.requester], [translate('ui.timing_of_application'), timestamp(item.requested_at)],
      [translate('ui.approver'), item.reviewer], [translate('ui.time_frame_for_approval'), item.reviewed_at ? timestamp(item.reviewed_at) : undefined],
      [translate('ui.source_cleanup_time'), item.cleanup_at ? timestamp(item.cleanup_at) : undefined], [translate('ui.source_clean_evidence'), item.cleanup_sha256],
    ]} />
    {item.status === 'pending' && placement.state !== 'held' && <p>{translate('ui.target_preset_is_no_longer_available_please_resubmitted_after_rej')}</p>}
    {decision ? <section aria-label={translate('ui.confirm_migration_clearance')}>
      <p>{decision === 'approve' ? translate('ui.approval_will_transfer_the_identity_and_address_of_the_virtual_ma') : translate('ui.refusal_will_put_an_end_to_this_move')}</p>
      <div className="row-actions">
        <button type="button" className="primary" disabled={busy} onClick={() => void run(
          () => reviewColdMigration(context.target, item, decision, signal), (updated) => {
            setSaved(updated)
            setDecision(undefined)
          },
        )}>{decision === 'approve' ? translate('ui.confirming_permission_to_move') : translate('ui.confirmed_denial_of_relocation')}</button>
        <button type="button" autoFocus disabled={busy} onClick={() => choose()}>{translate('ui.cancel')}</button>
      </div>
    </section> : <div className="row-actions">
      {canReview && placement.state === 'held' && <button type="button" onClick={() => choose('approve')}>{translate('ui.relocation_authorized')}</button>}
      {canReview && <button type="button" onClick={() => choose('reject')}>{translate('ui.refusal_to_move')}</button>}
      {canRelease && <button type="button" disabled={busy} onClick={() => void run(
        () => releasePlacement(placementPath, signal), refresh,
      )}>{translate('ui.release_rejected_target_reservation')}</button>}
    </div>}
  </>
}
