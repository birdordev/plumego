import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import type { BillingReportLink } from '../report-link'
import type { ProjectBudget } from './api'

const budgetStatus = {
  inactive: translate('ui.disabled_a8c3698b'), unavailable: translate('ui.waiting_for_full_cost'), normal: translate('ui.lower_than_warning_line'), warning: translate('ui.get_to_the_alert_line'), exceeded: translate('ui.reached_budget_level'),
}
const accountStatus = {
  account_unavailable: translate('ui.account_is_currently_not_readable'), report_missing: translate('ui.to_import'),
  amount_missing: translate('ui.lack_of_selected_cost_calibre'), allocation_missing: translate('ui.project_budget_allocation_missing'),
  allocation_inconsistent: translate('ui.project_budget_allocation_inconsistent'), center_missing: translate('ui.project_budget_center_missing'),
  observed: translate('ui.accounted'),
}

export function ProjectBudgetDetails({ budget, billLink }: { budget: ProjectBudget; billLink: BillingReportLink }) {
  const allocationColumns = budget.center ? [translate('ui.scaled_version')] : []
  return <section aria-labelledby="project-budget-heading">
    <h2 id="project-budget-heading">{budget.period} · {budget.currency}</h2>
    <DetailFields fields={[
      ...(budget.center ? [[translate('ui.cost_centre'), budget.center] as const] : []),
      [translate('ui.budget_status'), budgetStatus[budget.state]],
      [translate('ui.cumulative_cost'), budget.spent],
      [translate('ui.recorded_number'), budget.observed_accounts + ' / ' + budget.accounts.length],
      [translate('ui.budget_version'), budget.revision],
    ]} />
    <ConsoleTable columns={[translate('ui.cloud_account'), translate('ui.bill_status'), translate('ui.bill_version'), ...allocationColumns, translate('ui.costs')]} rows={budget.accounts.map((item) => ({
      key: item.account, cells: [item.account, accountStatus[item.state], item.report_revision
        ? <a {...billLink({ account: item.account, period: budget.period, source: budget.source, revision: item.report_revision })}>{translate('ui.billing_view_revision', item.report_revision)}
        </a> : undefined, ...(budget.center ? [item.allocation_revision] : []), item.amount],
    }))} />
  </section>
}
