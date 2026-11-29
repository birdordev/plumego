import { translate } from '../../../shared/i18n/runtime'
import { useState } from 'react'
import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { formatNumber } from '../../../shared/display/number'
import { timestamp } from '../../../shared/display/time'
import type { Allocation } from './schema'

export function AllocationResult({ value }: { value: Allocation }) {
  return <>
    <h2>{value.account} · {value.period}</h2>
    <DetailFields fields={[
      [translate('ui.bill_version'), value.report_current ? translate('ui.billing_current_revision', value.report_revision_text ?? value.report_revision) : translate('ui.billing_historical_revision', value.report_revision_text ?? value.report_revision)],
      [translate('ui.scaled_version'), value.current ? translate('ui.billing_current_revision', value.revision_text ?? value.revision) : translate('ui.billing_historical_revision', value.revision_text ?? value.revision)],
      [translate('ui.billing_records'), value.source_rows], [translate('ui.generate_time'), timestamp(value.created_at)],
      [translate('ui.statement_sha_256_1f7edaab'), <code>{value.report_sha256}</code>],
      [translate('ui.rule_sha_256'), <code>{value.policy_sha256}</code>],
    ]} />
    {value.invalid_tag_rows > 0 && <p>{translate('ui.billing_allocation_invalid_tag_count', formatNumber(value.invalid_tag_rows))}</p>}
    <AllocationTotals totals={value.totals} />
  </>
}

export function AllocationTotals({ totals }: { totals: Allocation['totals'] }) {
  const currencies = [...new Set(totals.map((total) => total.currency))]
  const [selected, setSelected] = useState(currencies[0] ?? '')
  const currency = currencies.includes(selected) ? selected : currencies[0]
  return <>
    <label>{translate('ui.view_original_currency')}<select value={currency ?? ''} onChange={(event) => setSelected(event.currentTarget.value)}>
      {currencies.map((item) => <option key={item}>{item}</option>)}
    </select></label>
    <ConsoleTable columns={[translate('ui.cost_centre'), translate('ui.bill_amount'), translate('ui.amortized_costs'), translate('ui.catalogue_price'), translate('ui.difference_between_catalogue_price_and_billing'), translate('ui.number_of_participating_lines')]}
      rows={totals.filter((total) => total.currency === currency).map((total) => ({
        key: total.center, cells: [
          total.center === 'unallocated' ? translate('ui.not_attributed') : total.center,
          total.billed_cost, total.effective_cost, total.list_cost, total.list_minus_billed, total.rows,
        ],
      }))} />
  </>
}
