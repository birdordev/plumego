import { useState } from 'react'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { setDetailNotice } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { actions } from '../labels'
import type { Operation } from '../schema'
import { decisionSchema, prepareReview, submitReview, type ReviewDecision, type ReviewReceipt } from './api'
import type { OperationAttempt } from '../forms/admission'
import { BatchReviewReceipt } from './ReviewReceipt'

type Props = { base: string; items: readonly Operation[]; stamp: number; onSaved: () => void }

export function ReviewPanel({ base, items, stamp, onSaved }: Props) {
  const [attempt, setAttempt] = useState<{ request: OperationAttempt; decision: ReviewDecision }>()
  const [receipt, setReceipt] = useState<ReviewReceipt>()
  if (receipt) return <BatchReviewReceipt receipt={receipt} requestKey={attempt?.request.key} />

  async function submit(form: FormData) {
    let draft = attempt
    if (!draft) {
      const decision = decisionSchema.safeParse(form.get('decision'))
      if (!decision.success) throw new Error(translate('operations.batchReview.selectDecision'))
      draft = { decision: decision.data, request: prepareReview(base, items, decision.data) }
      setAttempt(draft)
    }
    return submitReview(base, draft.request, items, draft.decision)
  }

  return <>
    <p>{translate('operations.batchReview.description')}</p>
    <ConsoleTable columns={[translate('operations.batchReview.operation'), translate('ui.actions'), translate('ui.account_geographical'),
      translate('ui.resource_id'), translate('operations.batchReview.volume')]} rows={items.map((item) => ({
      key: item.id, cells: [item.id, actions[item.action as keyof typeof actions] ?? item.action, [item.account, item.region].join(' / '),
        item.asset_id, [item.volume_id, item.device].filter(Boolean).join(' / ') || '—'],
    }))} />
    <DetailForm stamp={stamp} submitLabel={translate('operations.batchReview.confirm')} onSubmit={submit} onSaved={(result) => {
      setReceipt(result.receipt)
      setDetailNotice(stamp, result.recovered ? translate('operations.batchReview.recovered') : translate('operations.batchReview.saved'))
      onSaved()
    }}>
      {attempt ? <label>{translate('operations.batchReview.key')}<input readOnly value={attempt.request.key} /></label>
        : <label>{translate('operations.batchReview.decision')}<select name="decision" defaultValue="" required>
          <option value="">{translate('operations.batchReview.selectDecision')}</option>
          <option value="approve">{translate('operations.batchReview.approve')}</option>
          <option value="reject">{translate('operations.batchReview.reject')}</option>
        </select></label>}
    </DetailForm>
  </>
}
