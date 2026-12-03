import { useState } from 'react'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { DetailForm } from '../../../shared/detail/DetailForm'
import { openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { lookupReview, reviewKey, type ReviewReceipt } from './api'
import { BatchReviewReceipt } from './ReviewReceipt'

export function openReviewReceiptLookup(base: string) {
  openDetail(translate('operations.batchReview.lookup'), (stamp, signal) => <ReceiptLookup base={base} stamp={stamp} signal={signal} />)
}

function ReceiptLookup({ base, stamp, signal }: { base: string; stamp: number; signal: AbortSignal }) {
  const [receipt, setReceipt] = useState<ReviewReceipt>()
  return <>
    <DetailForm stamp={stamp} submitLabel={translate('operations.batchReview.lookup')} onSaved={setReceipt} onSubmit={async (form) => {
      setReceipt(undefined)
      const key = reviewKey.safeParse(form.get('key'))
      if (!key.success) throw new Error(translate('operations.batchReview.invalidKey'))
      try {
        return await lookupReview(base, key.data, signal)
      } catch (error) {
        if (error instanceof ConsoleRequestError && error.status === 404) throw new Error(translate('operations.batchReview.missing'))
        throw error
      }
    }}>
      <label>{translate('operations.batchReview.key')}<input name="key" required maxLength={128} autoComplete="off" /></label>
    </DetailForm>
    {receipt && <BatchReviewReceipt receipt={receipt} />}
  </>
}
