import { translate } from '../../../shared/i18n/runtime'
import type { FormEvent } from 'react'
import { formText } from '../../../shared/detail/form-values'
import { AllocationEditor } from './AllocationEditor'
import { AllocationResult } from './AllocationResult'
import { allocationQuerySchema } from './schema'
import { useAllocation } from './useAllocation'

export default function AllocationPage({ base }: { base: string }) {
  const { result, load, rejectQuery } = useAllocation(base)

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const query = allocationQuerySchema.safeParse({
      account: formText(data, 'account'), period: formText(data, 'period'), source: formText(data, 'source'),
      revision: formText(data, 'revision') || undefined,
      allocation_revision: formText(data, 'allocation_revision') || undefined,
    })
    if (query.success) void load(query.data)
    else rejectQuery()
  }

  return (
    <section aria-labelledby="title" aria-busy={result.state === 'loading'}>
      <form className="filters" onSubmit={submit}>
        <label>{translate('ui.cloud_account')}<input name="account" required maxLength={128} /></label>
        <label>{translate('ui.term')}<input name="period" type="month" required placeholder={translate('ui.billing_period_placeholder')} /></label>
        <label>{translate('ui.source_of_bill')}<select name="source">
          <option value="native">{translate('ui.vendor_s_bills')}</option>
          <option value="focus-1.0">{translate('ui.focus_billing_source')}</option>
        </select></label>
        <label>{translate('ui.bill_version')}<input name="revision" inputMode="numeric" pattern="[1-9][0-9]{0,18}" maxLength={19} placeholder={translate('ui.current_version')} /></label>
        <label>{translate('ui.scaled_version')}<input name="allocation_revision" inputMode="numeric" pattern="[1-9][0-9]{0,18}" maxLength={19} placeholder={translate('ui.current_version')} /></label>
        <button type="submit" className="primary">{translate('ui.query_sharing')}</button>
      </form>
      {result.state === 'loading' ? <p role="status">{translate('ui.reading_share')}</p> : null}
      {result.state === 'error' ? <p role="alert" className="notice" data-error="true">{result.message}</p> : null}
      {result.state === 'ready' ? <AllocationResult value={result.value} /> : null}
      <details>
        <summary>{translate('ui.preview_and_release_of_contributions')}</summary>
        <AllocationEditor key={base} base={base} />
      </details>
    </section>
  )
}
