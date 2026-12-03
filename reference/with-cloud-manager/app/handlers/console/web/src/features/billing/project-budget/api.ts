import { translate } from '../../../shared/i18n/runtime'
import { z } from 'zod'
import { ConsoleRequestError } from '../../../shared/api/requests'
import { account, time } from '../../../shared/api/fields'
import { request } from '../../session/client'
import { budgetInputSchema, budgetKeySchema } from '../budgets/schema'
import { billingAmount, billingRevision } from '../schema'

export const centerPattern = String.raw`[a-z0-9][a-z0-9_\-]{0,63}`
export const projectBudgetKey = budgetKeySchema.omit({ account: true }).extend({
  center: z.string().regex(new RegExp('^' + centerPattern + '$')).optional(),
})
const state = z.enum(['inactive', 'unavailable', 'normal', 'warning', 'exceeded'])
const accountStatus = z.object({
  account, state: z.enum(['account_unavailable', 'report_missing', 'amount_missing', 'allocation_missing',
    'allocation_inconsistent', 'center_missing', 'observed']),
  report_revision: billingRevision.optional(), allocation_revision: billingRevision.optional(), amount: billingAmount.optional(),
}).refine((item) => (item.state === 'observed') === (item.amount !== undefined))

export const projectBudgetInput = budgetInputSchema.safeExtend({
  accounts: z.array(account).min(1).max(100).refine((items) => new Set(items).size === items.length),
})

const projectBudgetSchema = projectBudgetKey.extend({
  id: z.uuid(), limit: budgetInputSchema.shape.limit, warning_percent: budgetInputSchema.shape.warning_percent, enabled: z.boolean(),
  revision: billingRevision, updated_at: time, state, spent: billingAmount.optional(), observed_accounts: z.int().nonnegative(),
  accounts: z.array(accountStatus).min(1).max(100),
}).refine((budget) => budget.observed_accounts === budget.accounts.filter((item) => item.state === 'observed').length &&
  (budget.spent !== undefined) === (budget.observed_accounts === budget.accounts.length))

export type ProjectBudget = z.infer<typeof projectBudgetSchema>
export type ProjectBudgetInput = z.infer<typeof projectBudgetInput>

function validateResult(path: string, budget: ProjectBudget) {
  const params = new URLSearchParams(path.split('?')[1])
  if (budget.period !== params.get('period') || budget.source !== params.get('source') ||
    budget.currency !== params.get('currency') || budget.basis !== params.get('basis') ||
    budget.center !== (params.get('center') ?? undefined)) {
    throw new Error(translate('ui.the_budget_results_were_not_consistent_with_the_query_conditions'))
  }
  return budget
}

export async function readProjectBudget(path: string, signal: AbortSignal) {
  try {
    return validateResult(path, await request(path, { signal }, projectBudgetSchema))
  } catch (error) {
    if (error instanceof ConsoleRequestError && error.status === 404) return undefined
    throw error
  }
}

export async function saveProjectBudget(path: string, input: ProjectBudgetInput, revision: string | undefined, signal: AbortSignal) {
  return validateResult(path, await request(path, {
    method: revision ? 'PUT' : 'POST', body: JSON.stringify(input), match: revision, signal,
  }, projectBudgetSchema))
}
