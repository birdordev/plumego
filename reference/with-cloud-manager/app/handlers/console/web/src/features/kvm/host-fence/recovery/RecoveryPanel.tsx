import { translate } from '../../../../shared/i18n/runtime'
import { useCallback, useState } from 'react'
import { requestErrorMessage } from '../../../../shared/api/requests'
import { useResourceRead } from '../../../../shared/api/useResourceRead'
import { DetailFields } from '../../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../../shared/detail/store'
import { useDetailAction } from '../../../../shared/detail/useDetailAction'
import { timestamp } from '../../../../shared/display/time'
import { sessionSnapshot } from '../../../session/store'
import { readHost, readVM } from '../../api'
import { vmStatus } from '../../labels'
import { readRecovery, reviewRecovery } from './api'
import type { RecoveryContext } from './open'
import { RecoveryRequestForm } from './RecoveryRequestForm'
import { observationLabels, observationsFor, type Recovery } from './schema'

type Props = { context: RecoveryContext; stamp: number; signal: AbortSignal; refresh: () => void }

const labels = { pending: translate('ui.recovery_pending_approval'), approved: translate('ui.resume_approved'), rejected: translate('ui.restore_rejected') }

export default function RecoveryPanel({ context, stamp, signal, refresh }: Props) {
  const read = useCallback((target: string, requestSignal: AbortSignal) => Promise.all([
    readVM(target, requestSignal), readHost(context.hostTarget, requestSignal), readRecovery(target, requestSignal),
  ]), [context.hostTarget])
  const result = useResourceRead(context.target, read, signal)
  const [saved, setSaved] = useState<Recovery>()
  const [action, setAction] = useState<'request' | 'approve' | 'reject'>()
  const { busy, run } = useDetailAction(stamp)

  function choose(next?: typeof action) {
    setDetailNotice(stamp)
    setAction(next)
  }

  function showReceipt(receipt: Recovery) {
    setSaved(receipt)
    setAction(undefined)
  }

  const toolbar = <div className="row-actions">
    <button type="button" disabled={busy} onClick={context.back}>{translate('ui.back_to_host_fencing')}</button>
    <button type="button" disabled={busy} onClick={refresh}>{translate('ui.refresh_restore_record')}</button>
  </div>
  if (result.state !== 'ready') return <>
    {toolbar}
    {result.state === 'error' ? <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>
      : <p role="status">{translate('ui.checking_the_current_status_of_the_host_and_virtual_machine')}</p>}
  </>

  const [vm, host, view] = result.data
  const { item } = context
  const receipt = saved ?? view.recovery
  const pending = receipt?.status === 'pending'
  const current = vm.id === item.vm_id && vm.host === host.id && vm.revision === item.vm_revision && vm.state === item.state &&
    vm.generation < host.generation && host.uuid === context.host.uuid && host.generation === context.host.generation &&
    host.revision === context.host.revision && host.fence_state === 'fenced' && observationsFor(vm.state).length > 0
  const canRequest = context.role === 'admin' && current && !pending && saved?.status !== 'approved'
  const canReject = context.role === 'approver' && receipt?.vm_id === vm.id && pending &&
    receipt.requester !== sessionSnapshot()?.profile.principal
  const canApprove = canReject && current && receipt.vm_revision === vm.revision && receipt.host_uuid === host.uuid &&
    receipt.fence_generation === host.generation && receipt.source_state === vm.state && observationsFor(vm.state).includes(receipt.observed)

  return <>
    <DetailFields fields={[
      [translate('ui.virtual_machine'), vm.id], [translate('ui.task_status'), vmStatus(saved?.result_state ?? vm.state)], [translate('ui.original_task_version'), item.vm_revision],
      [translate('ui.cebu_host'), context.host.id], [translate('ui.fencing_generation'), context.host.generation],
    ]} />
    {!action && toolbar}
    {!current && !saved && <p>{translate('ui.approving_or_registering_new_evidence_requires_the_current_fencin')}</p>}
    {receipt ? <DetailFields fields={[
      [translate('ui.restore_id'), receipt.recovery_id], [translate('ui.restore_status'), labels[receipt.status]], [translate('ui.in_situ_observations'), observationLabels[receipt.observed]],
      [translate('ui.first_evidence_sha_256'), receipt.evidence_sha256], [translate('ui.second_independent_evidence_sha_256'), receipt.second_evidence_sha256],
      [translate('ui.applicant'), receipt.requester], [translate('ui.timing_of_application'), timestamp(receipt.requested_at)], [translate('ui.approver'), receipt.reviewer],
      [translate('ui.time_frame_for_approval'), timestamp(receipt.reviewed_at)], [translate('ui.result'), receipt.result_state && vmStatus(receipt.result_state)],
    ]} /> : <p>{translate('ui.there_is_no_request_for_reinstatement')}</p>}
    {action === 'request' && canRequest && <RecoveryRequestForm target={context.target} host={host} vm={vm} stamp={stamp}
      signal={signal} cancel={() => choose()} onSaved={showReceipt} />}
    {receipt && ((action === 'approve' && canApprove) || (action === 'reject' && canReject)) && <section aria-label={translate('ui.confirmation_of_resumption_of_approval')}>
      <p>{action === 'approve' ? translate('ui.approval_will_update_the_virtual_machine_mission_status_and_the_c') : translate('ui.the_request_was_refused_and_the_original_task_remains_to_be_dispo')}</p>
      <div className="row-actions">
        <button type="button" className="primary" disabled={busy} onClick={() => void run(
          () => reviewRecovery(context.target, receipt, action, signal), showReceipt,
        )}>{action === 'approve' ? translate('ui.confirmation_of_recovery') : translate('ui.confirmed_refusal_to_resume')}</button>
        <button type="button" autoFocus disabled={busy} onClick={() => choose()}>{translate('ui.cancel')}</button>
      </div>
    </section>}
    {!action && <div className="row-actions">
      {canRequest && <button type="button" onClick={() => choose('request')}>{translate('ui.registration_and_restoration_of_evidence')}</button>}
      {canApprove && <button type="button" onClick={() => choose('approve')}>{translate('ui.recovered')}</button>}
      {canReject && <button type="button" onClick={() => choose('reject')}>{translate('ui.refuse_recovery')}</button>}
    </div>}
  </>
}
