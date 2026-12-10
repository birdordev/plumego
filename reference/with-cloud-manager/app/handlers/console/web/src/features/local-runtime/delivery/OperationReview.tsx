import { useState } from 'react'
import { sessionSnapshot } from '@/features/session/store'
import { requestErrorMessage } from '@/shared/api/requests'
import { DetailFields } from '@/shared/components/DetailFields'
import { translate } from '@/shared/i18n/runtime'
import { dateText } from '../format'
import { reviewPlan, type LocalOperation } from './api'
import { operationActions, operationKinds, operationStatuses, receiptStates } from './labels'

export function OperationReview({ target, entry, saved }: { target: string; entry: LocalOperation; saved: (entry: LocalOperation) => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const session = sessionSnapshot()
  const anotherUser = session?.profile.principal !== entry.requester
  const admin = session?.project.role === 'admin'
  const approver = session?.project.role === 'approver'
  const claimExpired = entry.claim_until && new Date(entry.claim_until) <= new Date()
  const { plan, receipt } = entry

  async function decide(action: 'approve' | 'cancel' | 'abandon') {
    setError('')
    setBusy(true)
    try {
      saved(await reviewPlan(target, entry, action))
    } catch (reason) {
      setError(requestErrorMessage(reason))
    } finally {
      setBusy(false)
    }
  }

  return <section>
    <h3>{entry.id}</h3>
    <DetailFields fields={[
      [translate('ui.resource_type'), operationKinds[plan.kind] ?? plan.kind],
      [translate('ui.operation'), operationActions[plan.action] ?? plan.action],
      [translate('pod.release_target'), plan.target],
      [translate('pod.release_version'), plan.version ?? '—'],
      [translate('ui.status'), operationStatuses[entry.status] ?? entry.status],
      [translate('delivery.requester'), entry.requester],
      [translate('ui.approver'), entry.approver ?? '—'],
      [translate('pod.created'), dateText(entry.created_at)],
      [translate('delivery.fingerprint'), <code>{plan.sha256}</code>],
      [translate('pod.release_receipt'), receipt ? receiptStates[receipt.state] ?? receipt.state : '—'],
    ]} />
    <div className="row-actions">
      {entry.status === 'requested' && approver && anotherUser ?
        <button type="button" disabled={busy} onClick={() => { void decide('approve') }}>{translate('ui.approve')}</button> : null}
      {(entry.status === 'requested' || entry.status === 'approved') && admin ?
        <button type="button" disabled={busy} onClick={() => { void decide('cancel') }}>{translate('delivery.cancel')}</button> : null}
      {entry.status === 'uncertain' && admin && anotherUser && claimExpired ?
        <button type="button" disabled={busy} onClick={() => { void decide('abandon') }}>{translate('delivery.abandon')}</button> : null}
    </div>
    {error ? <p role="alert">{error}</p> : null}
  </section>
}
