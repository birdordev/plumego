import { useState } from 'react'
import { openDetail } from '../../../shared/detail/store'
import { translate } from '../../../shared/i18n/runtime'
import { operationsCollection } from '../history/collection'
import { OperationsTable } from '../history/OperationsTable'
import type { Operation } from '../schema'
import { canSelectForReview, maxReviewItems } from './api'
import { ReviewPanel } from './ReviewPanel'

export function ReviewQueueTable({ base, items }: { base: string; items: readonly Operation[] }) {
  const [selection, setSelection] = useState<Map<string, string>>(() => new Map())
  const observation = (item: Operation) => item.updated_at ?? item.created_at
  const selected = items.filter((item) => canSelectForReview(item) && selection.get(item.id) === observation(item))

  function update(item: Operation, checked: boolean) {
    setSelection((previous) => {
      const eligible = items.filter((entry) => canSelectForReview(entry) && previous.get(entry.id) === observation(entry))
      const next = new Map(eligible.map((entry) => [entry.id, observation(entry)]))
      if (checked && next.size < maxReviewItems) next.set(item.id, observation(item))
      if (!checked) next.delete(item.id)
      return next
    })
  }

  return <>
    <div className="row-actions">
      <button type="button" disabled={selected.length === 0} onClick={() => openDetail(translate('operations.batchReview.preview'),
        (stamp) => <ReviewPanel base={base} items={selected} stamp={stamp} onSaved={() => {
          setSelection(new Map())
          void operationsCollection.refresh()
        }} />)}>{translate('operations.batchReview.preview')}</button>
      <span aria-live="polite">{translate('operations.batchReview.selection', selected.length, maxReviewItems)}</span>
    </div>
    <OperationsTable items={items} showDeadline showQueueIssue={false} renderSelection={(item) => {
      if (!canSelectForReview(item)) return '—'
      const checked = selection.get(item.id) === observation(item)
      return <input type="checkbox" checked={checked} disabled={!checked && selected.length >= maxReviewItems}
        aria-label={translate('operations.batchReview.selectOperation', item.id)} onChange={(event) => update(item, event.target.checked)} />
    }} />
  </>
}
