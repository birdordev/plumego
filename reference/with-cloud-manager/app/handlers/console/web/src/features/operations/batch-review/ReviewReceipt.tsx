import { translate } from '../../../shared/i18n/runtime'
import { DetailFields } from '../../../shared/components/DetailFields'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { StateBadge } from '../../../shared/components/RowAction'
import type { ReviewReceipt } from './api'

export function BatchReviewReceipt({ receipt, requestKey }: { receipt: ReviewReceipt; requestKey?: string }) {
  return <>
    <DetailFields fields={[
      [translate('operations.batchReview.receipt'), receipt.id],
      [translate('operations.batchReview.decision'), receipt.decision === 'approve'
        ? translate('operations.batchReview.approve') : translate('operations.batchReview.reject')],
    ]} />
    {requestKey && <label>{translate('operations.batchReview.key')}<input readOnly value={requestKey} /></label>}
    <ConsoleTable columns={[translate('operations.batchReview.operation'), translate('ui.status')]} rows={receipt.items.map(({ id, status }) => ({
      key: id, cells: [id, <StateBadge status={status} />],
    }))} />
  </>
}
