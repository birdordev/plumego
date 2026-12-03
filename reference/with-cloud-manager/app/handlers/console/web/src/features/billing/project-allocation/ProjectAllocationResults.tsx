import type { ReactNode } from 'react'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { providerName } from '../../../shared/display/providers'
import { timestamp } from '../../../shared/display/time'
import { translate } from '../../../shared/i18n/runtime'
import type { BillingReportLink } from '../report-link'
import type { ProjectAllocationSummary } from './api'

const stateLabels = {
  missing_report: translate('ui.to_import'),
  no_currency: translate('ui.project_allocation_no_currency'),
  missing_allocation: translate('ui.project_allocation_missing'),
  inconsistent_allocation: translate('ui.project_allocation_inconsistent'),
  allocated: translate('ui.project_allocation_allocated'),
}

type Props = {
  summary: ProjectAllocationSummary
  billLink: BillingReportLink
  accountPages: ReactNode
  centerPages: ReactNode
}

export function ProjectAllocationResults({ summary, billLink, accountPages, centerPages }: Props) {
  const coverage = summary.coverage
  return <div className="collection-page">
    <section aria-labelledby="allocation-coverage-title">
      <h2 id="allocation-coverage-title">{translate('ui.project_allocation_coverage')}</h2>
      <p className="minor">{translate('ui.billing_summary_timestamp', timestamp(summary.as_of))}</p>
      {coverage.eligible_accounts > 0 && !coverage.complete && <p role="status">{translate('ui.project_allocation_partial')}</p>}
      <ConsoleTable columns={[translate('ui.original_currency'), translate('ui.account_issued'),
        translate('ui.project_allocation_accounts'), translate('ui.project_allocation_reported_amount'),
        translate('ui.project_allocation_allocated_amount')]} rows={[{ key: summary.period, cells: [
        summary.currency, `${coverage.published_accounts} / ${coverage.eligible_accounts}`,
        `${coverage.allocated_accounts} / ${coverage.currency_accounts}`, coverage.reported_billed_cost, coverage.allocated_billed_cost,
      ] }]} />
    </section>
    <section aria-labelledby="allocation-centers-title">
      <h2 id="allocation-centers-title">{translate('ui.cost_centre')}</h2>
      <ConsoleTable columns={[translate('ui.cost_centre'), translate('ui.project_allocation_contributors'), translate('ui.bill_amount'),
        translate('ui.amortized_costs'), translate('ui.catalogue_price')]} rows={summary.centers.map((item) => ({ key: item.center, cells: [
        item.center, item.accounts, item.billed_cost, item.effective_cost, item.list_cost,
      ] }))} />
      {centerPages}
    </section>
    <section aria-labelledby="allocation-accounts-title">
      <h2 id="allocation-accounts-title">{translate('ui.account_details')}</h2>
      <ConsoleTable columns={[translate('ui.cloud_account'), translate('ui.cloud_provider'), translate('ui.publish_status'),
        translate('ui.bill_amount'), translate('ui.source_version'), translate('ui.scaled_version')]}
      rows={summary.accounts.map((item) => ({ key: item.account, cells: [
        item.account, providerName(item.provider), stateLabels[item.state], item.billed_cost,
        item.report && <a {...billLink({ account: item.account, period: summary.period, source: summary.source, revision: item.report.revision })}>
          {translate('ui.billing_view_revision', item.report.revision)}
        </a>, item.allocation?.revision,
      ] }))} />
      {accountPages}
    </section>
  </div>
}
