import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { providerName } from '../../../shared/display/providers'
import { timestamp } from '../../../shared/display/time'
import type { BillingReportLink } from '../report-link'
import type { ProjectBillingSummary } from './api'
import './styles.css'

export function BillingSummaryResults({ summary, billLink }: { summary: ProjectBillingSummary; billLink: BillingReportLink }) {
  const source = summary.source
  return <div className="collection-page billing-summary-results">
    <section className="billing-summary-months" aria-labelledby="billing-monthly-title">
      <h2 id="billing-monthly-title">{(translate('ui.monthly_summary') + ' ')}{summary.currency}</h2>
      <p className="minor">{(translate('ui.statistics_time') + ' ')}{timestamp(summary.as_of)}{translate('ui.the_costs_are_summarized_on_the_basis_of_published_bills')}</p>
      <ConsoleTable columns={[translate('ui.term'), translate('ui.account_issued'), translate('ui.contains_this_currency'), translate('ui.bill_amount'), translate('ui.amortized_costs'), translate('ui.catalogue_price'), translate('ui.total_reconciliation_control'), translate('ui.variance_8a31af5a')]}
        rows={summary.months.map((item) => ({ key: item.period, cells: [
          item.period, `${item.published_accounts} / ${item.eligible_accounts}`, item.currency_accounts,
          item.total?.billed_cost, item.total?.effective_cost, item.total?.list_cost, item.total?.expected_billed_cost, item.total?.variance,
        ] }))} />
    </section>
    <section className="billing-summary-accounts" aria-labelledby="billing-account-title">
      <h2 id="billing-account-title">{translate('ui.account_bill')}</h2>
      <ConsoleTable columns={[translate('ui.term'), translate('ui.cloud_account'), translate('ui.cloud_provider'), translate('ui.publish_status'), translate('ui.billed_amount_0', summary.currency), translate('ui.source_version')]}
        rows={summary.accounts.map((item) => ({ key: item.period + '/' + item.account, cells: [
          item.period, item.account, providerName(item.provider),
          item.report ? item.report.rows === 0 ? translate('ui.issued_zero_records') : translate('ui.published') : translate('ui.to_import'), item.billed_cost,
          item.report ? <a {...billLink({ account: item.account, period: item.period, source, revision: item.report.revision })}>{(translate('ui.view_version') + ' ')}{item.report.revision}
          </a> : undefined,
        ] }))} />
    </section>
  </div>
}
