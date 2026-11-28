import { translate } from '../../../shared/i18n/runtime'
import { useCallback, useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields, type DetailField } from '../../../shared/components/DetailFields'
import { setDetailNotice } from '../../../shared/detail/store'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { timestamp } from '../../../shared/display/time'
import { sessionSnapshot, type Project } from '../../session/store'
import { readHost } from '../api'
import { readCleanup, reviewCleanup } from './api'
import { CleanupResolution } from './CleanupResolution'
import { statuses, type Cleanup } from './schema'

type Props = {
  target: string; sitePath: string; role: Project['role']; stamp: number; signal: AbortSignal
  back: () => void; refresh: () => void
}

function receiptFields(job: Cleanup): DetailField[] {
  const fields: DetailField[] = [
    [translate('ui.clear_id'), job.cleanup_id], [translate('ui.status'), statuses[job.status]], [translate('ui.virtual_machine'), job.vm_id],
    [translate('ui.place_id'), job.placement_id], [translate('ui.host_at_the_site'), job.host], [translate('ui.original_acting_substitute'), job.host_generation],
    [translate('ui.clean_version'), job.revision], [translate('ui.backup_id'), job.backup_image_id], [translate('ui.retain_strategic_evidence_sha_256'), job.evidence_sha256],
    [translate('ui.applicant'), job.requester], [translate('ui.timing_of_application'), timestamp(job.requested_at)], [translate('ui.approver'), job.reviewer],
  ]
  for (const [label, value] of [
    [translate('ui.time_for_approval_or_rejection'), job.reviewed_at], [translate('ui.send_time'), job.dispatched_at],
    [translate('ui.first_confirmation_of_missing'), job.first_absent_at], [translate('ui.end_time_f5027644'), job.finished_at],
  ] as const) {
    if (value) fields.push([label, timestamp(value)])
  }
  if (job.resolved_by) fields.push([translate('ui.clearer'), job.resolved_by], [translate('ui.on_site_evidence_sha_256'), job.resolution_sha256],
    [translate('ui.second_independent_evidence_sha_256'), job.second_resolution_sha256])
  return fields
}

export default function CleanupReceipt({ target, sitePath, role, stamp, signal, back, refresh }: Props) {
  const read = useCallback(async (path: string, requestSignal: AbortSignal) => {
    const job = await readCleanup(path, requestSignal)
    const host = await readHost(sitePath + '/hosts/' + encodeURIComponent(job.host), requestSignal)
    return { job, host }
  }, [sitePath])
  const result = useResourceRead(target, read, signal)
  const [saved, setSaved] = useState<Cleanup>()
  const [action, setAction] = useState<'approve' | 'reject' | 'resolve'>()
  const { busy, run } = useDetailAction(stamp)

  function update(job: Cleanup) {
    setSaved(job)
    setAction(undefined)
  }

  function choose(next?: typeof action) {
    setDetailNotice(stamp)
    setAction(next)
  }

  return <>
    {!action && <div className="row-actions">
      <button type="button" onClick={back}>{translate('ui.back_to_clear_list')}</button>
      <button type="button" onClick={refresh}>{translate('ui.refresh_cleanup_reply')}</button>
    </div>}
    {result.state === 'loading' && <p role="status">{translate('ui.reading_cleanup_reply')}</p>}
    {result.state === 'error' && <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>}
    {result.state === 'ready' && renderReceipt(saved ?? result.data.job, result.data.host)}
  </>

  function renderReceipt(job: Cleanup, host: { generation: number; fence_state?: string }) {
    const principal = sessionSnapshot()?.profile.principal
    const reviewer = role === 'approver' && Boolean(principal) && principal !== job.requester
    const canApprove = job.status === 'pending' && host.generation === job.host_generation && !host.fence_state
    const canReject = job.status === 'pending' || job.status === 'approved'
    const canResolve = job.status === 'dispatched' && host.fence_state === 'fenced' && host.generation > job.host_generation
    return <>
      <DetailFields fields={receiptFields(job)} />
      {action === 'resolve' ? <CleanupResolution target={target} job={job} stamp={stamp} signal={signal}
        cancel={() => choose()} onSaved={update} /> : action ? <section aria-label={translate('ui.confirm_clearance_clearance')}>
        <p>{action === 'approve' ? translate('ui.after_approval_the_binding_agent_can_obtain_removal_authorization') : translate('ui.when_rejected_the_clean_up_application_was_closed_and_the_origina')}</p>
        <div className="row-actions">
          <button type="button" className="primary" disabled={busy} onClick={() => void run(
            () => reviewCleanup(target, job.revision, action, signal), update,
          )}>{action === 'approve' ? translate('ui.confirm_clearance') : translate('ui.confirmed_denial_of_cleanup')}</button>
          <button type="button" autoFocus disabled={busy} onClick={() => choose()}>{translate('ui.cancel')}</button>
        </div>
      </section> : reviewer && <div className="row-actions">
        {canApprove && <button type="button" onClick={() => choose('approve')}>{translate('ui.cleared')}</button>}
        {canReject && <button type="button" onClick={() => choose('reject')}>{translate('ui.refuse_cleanup')}</button>}
        {canResolve && <button type="button" onClick={() => choose('resolve')}>{translate('ui.based_on_evidence_from_the_scene')}</button>}
        {job.status === 'dispatched' && !canResolve && <p>{translate('ui.on_site_settlement_requires_the_host_to_confirm_entry_into_the_ne')}</p>}
      </div>}
    </>
  }
}
