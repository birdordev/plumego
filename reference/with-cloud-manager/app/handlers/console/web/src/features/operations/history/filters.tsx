import { translate } from '../../../shared/i18n/runtime'
import { SelectField } from '../../../shared/components/SelectField'

const statuses = [
  ['', translate('ui.all_status')], ['awaiting_approval', translate('ui.pending_approval')], ['queued', translate('ui.queue')], ['applying', translate('ui.under_implementation')],
  ['observing', translate('ui.under_observation')], ['needs_review', translate('ui.pending_review')], ['succeeded', translate('ui.succeeded')], ['failed', translate('ui.failed')],
] as const

const queueIssues = [
  ['', translate('ui.all_operations')], ['anomaly', translate('ui.queue_abnormal')], ['overdue_recovery', translate('ui.leases_to_take_over_backlog')],
] as const

export function OperationFilters({ values }: { values: URLSearchParams }) {
  const reviewing = values.get('review') === 'pending'
  return <>
    <label>{translate('ui.account')}<input name="account" defaultValue={values.get('account') ?? ''} maxLength={128} /></label>
    <label>{translate('ui.region')}<input name="region" defaultValue={values.get('region') ?? ''} maxLength={128} /></label>
    {reviewing ? <input type="hidden" name="review" value="pending" /> : <>
      <SelectField label={translate('ui.status')} name="status" initialValue={values.get('status')} options={statuses} />
      <SelectField label={translate('ui.queuing_issues')} name="queue_issue" initialValue={values.get('queue_issue')} options={queueIssues} />
    </>}
  </>
}
