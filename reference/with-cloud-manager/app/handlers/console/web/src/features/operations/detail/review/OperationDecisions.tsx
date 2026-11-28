import { translate } from '../../../../shared/i18n/runtime'
import { useRef } from 'react'
import { setDetailNotice } from '../../../../shared/detail/store'
import { useDetailAction } from '../../../../shared/detail/useDetailAction'
import { request } from '../../../session/client'
import { operationsCollection } from '../../history/collection'
import { reviewChoices } from './review-policy'
import type { OperationDetail } from '../schema'

type Props = { operation: OperationDetail; target: string; stamp: number; approvalReady?: boolean; onSaved: () => void }

export function OperationDecisions({ operation, target, stamp, approvalReady = true, onSaved }: Props) {
  const { busy, run } = useDetailAction(stamp)
  const evidence = useRef<HTMLInputElement>(null)
  const record = useRef<HTMLInputElement>(null)
  const deployment = operation.bare_metal_deployment?.deployment

  function send(suffix: string, payload: Record<string, string | boolean | undefined>) {
    void run(() => request(target + '/' + suffix, { method: 'POST', body: JSON.stringify(payload) }), () => {
      onSaved()
      void operationsCollection.refresh()
    })
  }

  if (operation.status === 'awaiting_approval') return <>
    <div className="row-actions">
      <button type="button" disabled={busy || !approvalReady || (deployment != null && deployment.state !== 'pending')} onClick={() => send('approval', {
        decision: 'approve', deployment_id: deployment?.id,
      })}>{translate('ui.approve')}</button>
      <button type="button" disabled={busy} onClick={() => void send('approval', { decision: 'reject' })}>{translate('ui.reject')}</button>
      {operation.action === 'power-on-bare-metal' && !deployment ?
        <button type="button" disabled={busy} onClick={onSaved}>{translate('ui.refresh_starter_details')}</button> : null}
    </div>
  </>
  const { observe, succeed, needsRecordID } = reviewChoices(operation)
  const repairQueue = Boolean(operation.queue_issue_reason) && observe
  if (operation.status !== 'needs_review' && !repairQueue) return null

  function review(decision?: string) {
    const providerID = record.current?.value.trim()
    if (!decision && needsRecordID && !providerID) return setDetailNotice(stamp, translate('ui.please_complete_the_verified_vendor_record_id'), true)
    const evidenceRef = evidence.current?.value.trim()
    if (!evidenceRef) return setDetailNotice(stamp, translate('ui.please_fill_in_the_evidence_references'), true)
    if (decision) void send('resolution', { decision, evidence_ref: evidenceRef, provider_request_id: operation.provider_request_id })
    else void send('retry-observation', {
      evidence_ref: evidenceRef, provider_resource_id: providerID, repair_queue: repairQueue || undefined,
    })
  }

  return <>
    <label>{translate('ui.reference_to_evidence')}<input ref={evidence} maxLength={200} /></label>
    {needsRecordID ? <label>{translate('ui.records_verified_by_vendor_audit_id')}<input ref={record} maxLength={128} /></label> : null}
    <div className="row-actions">
      {repairQueue ? <button type="button" disabled={busy} onClick={() => review()}>{translate('ui.fix_queues_and_restore_read_only_observations')}</button> : <>
        <button type="button" disabled={busy} onClick={() => review('failed')}>{translate('ui.record_failed')}</button>
        {observe ? <button type="button" disabled={busy} onClick={() => review()}>{translate('ui.restore_read_only_observations')}</button> : null}
        {succeed ? <button type="button" disabled={busy} onClick={() => review('succeeded')}>{translate('ui.record_success')}</button> : null}
      </>}
    </div>
  </>
}
