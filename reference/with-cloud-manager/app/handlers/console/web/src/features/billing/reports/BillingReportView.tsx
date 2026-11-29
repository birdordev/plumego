import { translate } from '../../../shared/i18n/runtime'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { formatNumber } from '../../../shared/display/number'
import { timestamp } from '../../../shared/display/time'
import type { BillingReport } from './schema'

export function BillingReportView({ report }: { report: BillingReport }) {
  const billed = report.source === 'native' ? translate('ui.vendor_bill_amount') : translate('ui.number_of_tickets_issued_focus')
  return <>
    <h2>{report.account} · {report.period}</h2>
    <DetailFields fields={[
      [translate('ui.version_5f76b2bf'), report.current ? translate('ui.billing_current_revision', report.revision) : translate('ui.billing_historical_revision', report.revision)],
      [translate('ui.published_in'), timestamp(report.imported_at)],
      [translate('ui.billing_records'), report.rows],
      [translate('ui.statement_sha_256'), <code>{report.sha256}</code>],
    ]} />
    <ConsoleTable columns={[translate('ui.original_currency'), billed, translate('ui.amortized_costs'), translate('ui.catalogue_price'), translate('ui.total_reconciliation_control'), translate('ui.variance_8a31af5a')]} rows={report.totals.map((total) => ({
      key: total.currency,
      cells: [total.currency, total.billed_cost, total.effective_cost, total.list_cost, total.expected_billed_cost, total.variance],
    }))} />
    <details>
      <summary>{translate('ui.billing_original_files_count', formatNumber(report.parts.length))}</summary>
      <ConsoleTable columns={[translate('ui.numbering'), 'SHA-256', translate('ui.bytes'), translate('ui.number_of_records')]} rows={report.parts.map((part) => ({
        key: String(part.number),
        cells: [part.number, <code>{part.sha256}</code>, part.bytes, part.rows],
      }))} />
    </details>
  </>
}
