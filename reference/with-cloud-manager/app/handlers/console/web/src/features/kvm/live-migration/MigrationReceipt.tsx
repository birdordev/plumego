import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { DetailFields, type DetailField } from '../../../shared/components/DetailFields'
import { useDetailAction } from '../../../shared/detail/useDetailAction'
import { timestamp } from '../../../shared/display/time'
import { sessionSnapshot, type Project } from '../../session/store'
import { readMigration, reviewMigration } from './api'
import { AbortMigrationForm } from './AbortMigrationForm'
import type { Migration } from './schema'
import { statuses } from './state'

type Props = {
  target: string; sitePath: string; role: Project['role']; stamp: number; signal: AbortSignal
  back: () => void; backLabel?: string; refresh: () => void
}

function receiptFields(item: Migration): DetailField[] {
  const fields: DetailField[] = [
    [translate('ui.move_id'), item.migration_id], [translate('ui.virtual_machine'), item.vm_id], [translate('ui.status'), statuses[item.status]],
    [translate('ui.host'), item.source_host], [translate('ui.target_host'), item.target_host],
    [translate('ui.applicant'), item.requester], [translate('ui.timing_of_application'), timestamp(item.requested_at)], [translate('ui.approver'), item.reviewer],
    [translate('ui.application_for_bound_vm_version'), item.vm_revision], [translate('ui.move_version'), item.revision],
  ]
  for (const [label, value] of [
    [translate('ui.time_frame_for_approval'), item.reviewed_at], [translate('ui.target_reporting_lead_time'), item.prepared_at], [translate('ui.send_time'), item.dispatched_at],
    [translate('ui.source_leave_time'), item.source_departed_at], [translate('ui.completion_time'), item.completed_at], [translate('ui.end_time'), item.aborted_at],
  ] as const) {
    if (value) fields.push([label, timestamp(value)])
  }
  if (item.prepared_source_uuid) fields.push([translate('ui.migration_prepared_source_uuid'), item.prepared_source_uuid])
  if (item.verified_source_uuid) fields.push([translate('ui.migration_verified_source_uuid'), item.verified_source_uuid])
  if (item.aborted_by) fields.push([translate('ui.terminator'), item.aborted_by], [translate('ui.termination_of_evidence_sha_256'), item.abort_evidence_sha256])
  return fields
}

export default function MigrationReceipt({ target, sitePath, role, stamp, signal, back, backLabel = translate('ui.return_migration_log'), refresh }: Props) {
  const result = useResourceRead(target, readMigration, signal)
  const [saved, setSaved] = useState<Migration>()
  const [action, setAction] = useState<'approve' | 'reject' | 'abort'>()
  const { busy, run } = useDetailAction(stamp)
  const item = saved ?? (result.state === 'ready' ? result.data : undefined)
  const reviewer = role === 'approver' && sessionSnapshot()?.profile.principal !== item?.requester

  function update(migration: Migration) {
    setSaved(migration)
    setAction(undefined)
  }

  return <>
    <div className="row-actions">
      <button type="button" disabled={busy || action === 'abort'} onClick={back}>{backLabel}</button>
      <button type="button" disabled={busy || action === 'abort'} onClick={refresh}>{translate('ui.refresh_migration_notifications')}</button>
    </div>
    {result.state === 'loading' && <p role="status">{translate('ui.loading_migration_notification')}</p>}
    {result.state === 'error' && <p role="alert" className="notice" data-error="true">{requestErrorMessage(result.error)}</p>}
    {item && <>
      <DetailFields fields={receiptFields(item)} />
      {action === 'abort' ? <AbortMigrationForm item={item} sitePath={sitePath} target={target} stamp={stamp} signal={signal}
        cancel={() => setAction(undefined)} onSaved={update} />
        : action ? <section aria-label={translate('ui.confirm_migration_clearance')}>
          <p>{action === 'approve' ? translate('ui.once_approved_the_computational_resources_for_the_target_host_wil') : translate('ui.when_rejected_the_application_will_be_closed_and_the_targeted_res')}</p>
          <div className="row-actions">
            <button type="button" className="primary" disabled={busy} onClick={() => void run(
              () => reviewMigration(target, action, item.vm_revision, signal), update,
            )}>{action === 'approve' ? translate('ui.confirming_permission_to_move') : translate('ui.confirmed_denial_of_relocation')}</button>
            <button type="button" autoFocus disabled={busy} onClick={() => setAction(undefined)}>{translate('ui.cancel')}</button>
          </div>
        </section> : reviewer && <div className="row-actions">
          {item.status === 'pending' && <button type="button" onClick={() => setAction('approve')}>{translate('ui.relocation_authorized')}</button>}
          {(item.status === 'pending' || item.status === 'approved') && <button type="button" onClick={() => setAction('reject')}>{translate('ui.refusal_to_move')}</button>}
          {(item.status === 'dispatched' || item.status === 'source_departed') &&
            <button type="button" onClick={() => setAction('abort')}>{translate('ui.verify_fencing_and_stop')}</button>}
        </div>}
    </>}
  </>
}
