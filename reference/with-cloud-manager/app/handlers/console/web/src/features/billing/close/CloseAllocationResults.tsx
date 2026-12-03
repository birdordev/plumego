import { ConsoleTable } from '../../../shared/components/ConsoleTable'
import { DetailFields } from '../../../shared/components/DetailFields'
import { translate } from '../../../shared/i18n/runtime'
import { issueText } from './issues'
import type { CloseEvidence } from './schema'

type Result = NonNullable<CloseEvidence['allocation']>
type Reference = NonNullable<CloseEvidence['accounts'][number]['approved_allocation']>

export function CloseAllocationResults({ allocation, eligible }: { allocation: Result; eligible: number }) {
  return <section aria-labelledby="billing-close-allocation-title">
    <h2 id="billing-close-allocation-title">{translate('ui.billing_close_allocation_title')}</h2>
    <DetailFields fields={[[translate('ui.billing_close_allocation_verified_accounts'), `${allocation.verified_accounts} / ${eligible}`]]} />
    {allocation.issue && <p role="status">{issueText([allocation.issue])}</p>}
    {allocation.totals.length > 0 &&
      <ConsoleTable columns={[translate('ui.cost_centre'), translate('ui.original_currency'), translate('ui.billing_close_expected_billed'),
        translate('ui.bill_amount'), translate('ui.billing_close_expected_effective'), translate('ui.amortized_costs'), translate('ui.result')]}
        rows={allocation.totals.map((row) => ({ key: row.currency + '/' + row.center, cells: [
          row.center, row.currency, row.expected_billed_cost, row.billed_cost, row.expected_effective_cost, row.effective_cost,
          issueText(row.issues) || translate('ui.succeeded'),
        ] }))} />}
  </section>
}

export function CloseAccountAllocation({ approved, current }: { approved: Reference; current?: Reference }) {
  return <DetailFields fields={[
    [translate('ui.billing_close_allocation_approved_revision'), approved.revision],
    [translate('ui.current_distribution_version'), current?.revision],
    [translate('ui.billing_close_allocation_approved_digest'), <code>{approved.policy_sha256}</code>],
    [translate('ui.billing_close_allocation_current_digest'), current && <code>{current.policy_sha256}</code>],
  ]} />
}
