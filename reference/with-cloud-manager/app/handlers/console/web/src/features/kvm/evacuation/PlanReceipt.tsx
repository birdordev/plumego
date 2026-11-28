import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields } from '../../../shared/components/DetailFields'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { timestamp } from '../../../shared/display/time'
import { cancelPlan, readPlan } from './api'
import { MemberFields } from './MemberFields'
import { planLabels } from './schema'

const results = new Map(Object.entries({
  source_rejoin_pending: translate('ui.hostage_re_entry_pending_approval'), capacity_unavailable: translate('ui.candidate_target_capacity_is_insufficient'), storage_retry: translate('ui.storage_not_available_pending_retry'),
  authorization_changed: translate('ui.authorisation_of_applicant_changed'), source_changed: translate('ui.source_host_changed'), vm_or_backup_changed: translate('ui.virtual_machine_or_backup_changed'),
  verified_target_unavailable: translate('ui.target_not_eligible_for_backup_verification'),
}))

export default function PlanReceipt({ target, admin, signal, stamp, back, refresh, openBatch }: {
  target: string; admin: boolean; signal: AbortSignal; stamp: number
  back: () => void; refresh: () => void; openBatch: (id: string) => void
}) {
  const result = useResourceRead(target, readPlan, signal)
  const [confirm, setConfirm] = useState(false)
  const { busy, run } = useDetailAction(stamp)
  const plan = result.state === 'ready' ? result.data : undefined
  const batch = plan?.batch_id
  return <>
    <div className="row-actions">
      <button type="button" onClick={back} disabled={busy}>{translate('ui.return_to_evacuation_desk')}</button>
      <button type="button" onClick={refresh} disabled={busy}>{translate('ui.update_pre_project_notifications')}</button>
      {admin && plan?.status === 'armed' && !confirm &&
        <button type="button" onClick={() => setConfirm(true)}>{translate('ui.rescission_of_evacuation_plan')}</button>}
      {batch && <button type="button" onClick={() => openBatch(batch)}>{translate('ui.view_generated_evacuation_batches')}</button>}
    </div>
    {result.state === 'loading' && <p role="status">{translate('ui.reading_evacuation_plan')}</p>}
    {result.state === 'error' && <p role="alert">{requestErrorMessage(result.error)}</p>}
    {plan && <>
      <DetailFields fields={[
        [translate('ui.pre_project_id'), plan.plan_id], [translate('ui.host'), plan.source_host], [translate('ui.registered_version'), plan.host_revision], [translate('ui.fencing_generation'), plan.source_fence_generation],
        [translate('ui.status'), plan.status === 'armed' ? plan.activated_at ? translate('ui.activated_waiting_for_controller') : translate('ui.waiting_for_independent_fencing_confirmation') : planLabels[plan.status]],
        [translate('ui.applicant'), plan.requester], [translate('ui.time_of_registration'), timestamp(plan.armed_at)],
        [translate('ui.activate_time'), plan.activated_at && timestamp(plan.activated_at)], [translate('ui.try_next_time'), plan.next_attempt_at && timestamp(plan.next_attempt_at)],
        [translate('ui.end_time'), plan.finished_at && timestamp(plan.finished_at)], [translate('ui.revoke_af0bc252'), plan.cancelled_by],
        [translate('ui.recent_results'), plan.last_result && (results.get(plan.last_result) ?? plan.last_result)],
      ]} />
      {confirm && <section aria-label={translate('ui.confirm_the_withdrawal')}>
        <p>{translate('ui.upon_withdrawal_the_plan_will_stop_waiting_for_quarantine_confirm')}</p>
        <div className="row-actions">
          <button type="button" className="primary" disabled={busy} onClick={() => void run(() => cancelPlan(target, signal), refresh)}>{translate('ui.confirm_the_withdrawal')}</button>
          <button type="button" autoFocus disabled={busy} onClick={() => setConfirm(false)}>{translate('ui.return_prescribed')}</button>
        </div>
      </section>}
      <h3>{translate('ui.registered_members')}</h3>
      <ol className="evacuation-list">{plan.items.map((item) => <li key={item.vm_id}><MemberFields member={item} /></li>)}</ol>
    </>}
  </>
}
