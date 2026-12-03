import { translate } from '../../../shared/i18n/runtime'
import { operationsCollection } from './collection'
import { CollectionPage } from '../../../shared/collection/CollectionPage'
import { useCollection } from '../../../shared/collection/useCollection'
import { OperationsTable } from './OperationsTable'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { OperationFilters } from './filters'
import { OperationBacklogButton } from '../backlog/OperationBacklogButton'
import { OperationBudgetButton } from '../budget/OperationBudgetButton'
import { openReviewReceiptLookup } from '../batch-review/ReceiptLookup'
import { ReviewQueueTable } from '../batch-review/ReviewQueueTable'

export default function OperationsPage({ canReview }: { canReview: boolean }) {
  const page = useCollection(operationsCollection)
  if (!page?.scope) return null
  const { base } = page.scope
  const query = new URLSearchParams(page.filters)
  const reviewing = query.get('review') === 'pending'
  const filters = <CollectionFilters values={page.filters} onApply={operationsCollection.applyFilters}
    clearTo={reviewing ? 'review=pending' : ''}>
    {(values) => <OperationFilters values={values} />}
  </CollectionFilters>

  function toggleReview() {
    if (reviewing) query.delete('review')
    else {
      query.delete('status')
      query.delete('queue_issue')
      query.set('review', 'pending')
    }
    void operationsCollection.applyFilters(query.toString())
  }

  return <CollectionPage {...page} onLoadNext={operationsCollection.loadNext} filters={filters}
    tools={<>
      {(canReview || reviewing) && <button type="button" aria-pressed={reviewing} onClick={toggleReview}>
        {translate('ui.operations_pending_my_review')}
      </button>}
      {canReview && <button type="button" onClick={() => openReviewReceiptLookup(base)}>{translate('operations.batchReview.lookup')}</button>}
      <OperationBacklogButton /><OperationBudgetButton />
    </>}>
    {canReview && reviewing ? <ReviewQueueTable key={`${page.generation}/${page.filters}`} base={base} items={page.items} />
      : <OperationsTable items={page.items} showQueueIssue={query.has('queue_issue')} showDeadline={reviewing} />}
  </CollectionPage>
}
