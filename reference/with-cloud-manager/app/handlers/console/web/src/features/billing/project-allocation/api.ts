import { z } from 'zod'
import { account, time } from '../../../shared/api/fields'
import { translate } from '../../../shared/i18n/runtime'
import { request } from '../../session/client'
import { billingAmount, billingDigest, billingRevision, period, source } from '../schema'

const provider = z.enum(['tencent-cvm', 'alibaba-ecs', 'huawei-ecs'])
const count = z.int().nonnegative()
const center = z.string().regex(/^[a-z0-9][a-z0-9_-]{0,63}$/)
const filters = z.object({
  period: period.refine((value) => Number(value.slice(0, 4)) >= 2000),
  source, currency: z.string().regex(/^[A-Z]{3}$/), provider: provider.optional(),
})

const coverage = z.object({
  eligible_accounts: count, published_accounts: count, currency_accounts: count,
  allocated_accounts: count, inconsistent_accounts: count, complete: z.boolean(),
  reported_billed_cost: billingAmount.optional(), allocated_billed_cost: billingAmount.optional(),
}).refine((data) =>
  data.allocated_accounts + data.inconsistent_accounts <= data.currency_accounts &&
  data.currency_accounts <= data.published_accounts && data.published_accounts <= data.eligible_accounts &&
  data.complete === (data.eligible_accounts > 0 && data.eligible_accounts === data.published_accounts &&
    data.currency_accounts === data.allocated_accounts))

const accountAllocation = z.object({
  account, provider, billed_cost: billingAmount.optional(),
  state: z.enum(['missing_report', 'no_currency', 'missing_allocation', 'inconsistent_allocation', 'allocated']),
  report: z.object({ revision: billingRevision, sha256: billingDigest, rows: count }).optional(),
  allocation: z.object({ revision: billingRevision, policy_sha256: billingDigest }).optional(),
})

const schema = filters.extend({
  as_of: time, coverage, accounts: z.array(accountAllocation).max(100),
  centers: z.array(z.object({
    center, accounts: z.int().positive(), billed_cost: billingAmount, effective_cost: billingAmount.optional(), list_cost: billingAmount.optional(),
  })).max(100),
  next_account: account.optional(), next_center: center.optional(),
})

export type ProjectAllocationSummary = z.infer<typeof schema>

export function validAllocationFilters(values: URLSearchParams) {
  return filters.safeParse(Object.fromEntries(values)).success
}

export async function readProjectAllocation(path: string, signal: AbortSignal) {
  const query = new URLSearchParams(path.split('?')[1])
  const report = await request(path, { signal }, schema)
  if (report.period !== query.get('period') || report.source !== query.get('source') || report.currency !== query.get('currency') ||
    (report.provider ?? '') !== (query.get('provider') ?? '') ||
    report.accounts.some((item) => report.provider && item.provider !== report.provider)) {
    throw new Error(translate('ui.the_summary_results_were_not_consistent_with_the_search_condition'))
  }
  return report
}
