import { translate } from '../../../shared/i18n/runtime'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ConsoleRequestError, requestErrorMessage } from '../../../shared/api/requests'
import { DetailFields } from '../../../shared/components/DetailFields'
import { formText } from '../../../shared/detail/form-values'
import { writeBudget } from './api'
import { budgetInputSchema, type Budget, type BudgetKey } from './schema'

const states = {
  inactive: translate('ui.disabled_a8c3698b'), unavailable: translate('ui.cost_calibration_not_available'), normal: translate('ui.lower_than_warning_line'), warning: translate('ui.get_to_the_alert_line'), exceeded: translate('ui.reached_budget_level'),
}

type Props = { base: string; scope: BudgetKey; budget?: Budget; onSaved: (budget: Budget) => void }

export function BudgetEditor({ base, scope, budget, onSaved }: Props) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const mounted = useRef(false)
  const writing = useRef(false)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (writing.current) return
    const data = new FormData(event.currentTarget)
    const input = budgetInputSchema.safeParse({
      limit: formText(data, 'limit').trim(), warning_percent: Number(data.get('warning_percent')), enabled: data.has('enabled'),
    })
    if (!input.success) {
      setError(translate('ui.the_level_must_be_positive_with_an_early_warning_ratio_of_1_to_99'))
      return
    }
    writing.current = true
    setBusy(true)
    setError('')
    try {
      const saved = await writeBudget(base, scope, input.data, budget?.revision)
      if (mounted.current) onSaved(saved)
    } catch (failure) {
      if (mounted.current) setError(failure instanceof ConsoleRequestError && [409, 412].includes(failure.status)
        ? translate('ui.the_budget_has_been_changed_and_should_be_re_inquiries_before_cha') : requestErrorMessage(failure))
    } finally {
      writing.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return <>
    <h2>{scope.account} · {scope.period} · {scope.currency}</h2>
    <DetailFields fields={[
      [translate('ui.source'), scope.source === 'native' ? translate('ui.vendor_s_bills') : 'FOCUS 1.0'],
      [translate('ui.cost_calibration'), scope.basis === 'billed' ? translate('ui.bill_amount') : translate('ui.amortized_costs')],
      [translate('ui.budget_status'), budget ? states[budget.state] : translate('ui.not_set_up_yet')],
      [translate('ui.cumulative_cost'), budget?.spent],
      [translate('ui.bill_version'), budget?.report_revision],
      [translate('ui.budget_version'), budget?.revision],
    ]} />
    <form className="catalog-form" onSubmit={(event) => void submit(event)} aria-busy={busy}>
      <fieldset className="detail-form-fields" disabled={busy}>
        <label>{translate('ui.budget_level')}<input name="limit" required inputMode="decimal" maxLength={39} defaultValue={budget?.limit} /></label>
        <label>{translate('ui.early_warning_rate')}<input name="warning_percent" type="number" min={1} max={99} step={1} required
          defaultValue={budget?.warning_percent ?? 80} /></label>
        <label><input name="enabled" type="checkbox" defaultChecked={budget?.enabled ?? true} />{translate('ui.activate_budget_alert')}</label>
        {error ? <p role="alert" className="notice" data-error="true">{error}</p> : null}
        <button type="submit" className="primary">{budget ? translate('ui.save_budget') : translate('ui.create_budget')}</button>
      </fieldset>
    </form>
  </>
}
