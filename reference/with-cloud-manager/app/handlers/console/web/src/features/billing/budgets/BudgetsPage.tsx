import { translate } from '../../../shared/i18n/runtime'
import type { FormEvent } from 'react'
import { formText } from '../../../shared/detail/form-values'
import { BudgetEditor } from './BudgetEditor'
import { budgetKeySchema } from './schema'
import { useBudgetLookup } from './useBudgetLookup'

export default function BudgetsPage({ base }: { base: string }) {
  const { result, load, showError, apply } = useBudgetLookup(base)

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const data = new FormData(event.currentTarget)
    const key = budgetKeySchema.safeParse({
      account: formText(data, 'account'), period: formText(data, 'period'), source: formText(data, 'source'),
      currency: formText(data, 'currency').trim().toUpperCase(), basis: formText(data, 'basis'),
    })
    if (key.success) void load(key.data)
    else showError(translate('ui.please_check_the_accounts_period_and_three_original_currency_code'))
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
        <label>{translate('ui.original_currency')}<input name="currency" required maxLength={3} placeholder={translate('ui.billing_currency_placeholder')} /></label>
        <label>{translate('ui.cost_calibration')}<select name="basis">
          <option value="billed">{translate('ui.bill_amount')}</option>
          <option value="effective">{translate('ui.amortized_costs')}</option>
        </select></label>
        <button className="primary" type="submit">{translate('ui.query_budget')}</button>
      </form>
      {result.state === 'loading' ? <p role="status">{translate('ui.reading_budget')}</p> : null}
      {result.state === 'error' ? <p role="alert" className="notice" data-error="true">{result.message}</p> : null}
      {result.state === 'ready' ? <BudgetEditor key={JSON.stringify([result.key, result.budget?.revision])} base={base}
        scope={result.key} budget={result.budget} onSaved={(budget) => apply(result.key, budget)} /> : null}
    </section>
  )
}
