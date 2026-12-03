import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { requestErrorMessage } from '../../../shared/api/requests'
import { useResourceRead } from '../../../shared/api/useResourceRead'
import { CollectionFilters } from '../../../shared/collection/CollectionFilters'
import { SelectField } from '../../../shared/components/SelectField'
import { ProjectBudgetDetails } from './ProjectBudgetDetails'
import { ProjectBudgetEditor } from './ProjectBudgetEditor'
import { centerPattern, projectBudgetKey, readProjectBudget } from './api'
import type { BillingReportLink } from '../report-link'

type Props = { base: string; filters: string; commitFilters: (input: string) => string; billLink: BillingReportLink }

export default function ProjectBudgetPage(props: Props) {
  return <ProjectBudgetScope key={JSON.stringify([props.base, props.filters])} {...props} />
}

function ProjectBudgetScope({ base, filters, commitFilters, billLink }: Props) {
  const [attempt, setAttempt] = useState(0)
  const valid = projectBudgetKey.safeParse(Object.fromEntries(new URLSearchParams(filters))).success
  const refresh = () => setAttempt((current) => current + 1)
  return <div className="collection-page">
    <CollectionFilters values={filters} onApply={(input) => { if (commitFilters(input) === filters) refresh() }}>{(values) => <>
      <label>{translate('ui.term')}<input name="period" type="month" min="2000-01" required defaultValue={values.get('period') ?? ''} /></label>
      <SelectField label={translate('ui.source_of_bill')} name="source" initialValue={values.get('source')} options={[[ 'native', translate('ui.vendor_s_bills') ], ['focus-1.0', 'FOCUS 1.0']]} />
      <label>{translate('ui.original_currency')}<input name="currency" required pattern="[A-Z]{3}" maxLength={3} defaultValue={values.get('currency') ?? 'CNY'} /></label>
      <SelectField label={translate('ui.cost_calibration')} name="basis" initialValue={values.get('basis')} options={[[ 'billed', translate('ui.bill_amount') ], ['effective', translate('ui.amortized_costs')]]} />
      <label>{translate('ui.cost_centre')}<input name="center" pattern={centerPattern} maxLength={64}
        placeholder={translate('ui.project_budget_all_cost_centers')} defaultValue={values.get('center') ?? ''} /></label>
    </>}</CollectionFilters>
    {filters && !valid && <p role="alert">{translate('ui.please_check_the_budget_period_the_original_currency_and_the_cost')}</p>}
    {valid && <>
      <div className="row-actions"><button type="button" onClick={refresh}>{translate('ui.refresh_budget')}</button></div>
      <ProjectBudgetResult key={attempt} target={base + '/billing/project-budget?' + filters} onSaved={refresh} billLink={billLink} />
    </>}
  </div>
}

function ProjectBudgetResult({ target, onSaved, billLink }: { target: string; onSaved: () => void; billLink: BillingReportLink }) {
  const result = useResourceRead(target, readProjectBudget)
  if (result.state === 'loading') return <p role="status">{translate('ui.reading_project_budget')}</p>
  if (result.state === 'error') return <p role="alert">{requestErrorMessage(result.error)}</p>
  return <>
    {result.data && <ProjectBudgetDetails budget={result.data} billLink={billLink} />}
    <ProjectBudgetEditor target={target} budget={result.data} onSaved={onSaved} />
  </>
}
