import { translate } from '../../../shared/i18n/runtime'
import { request } from '../../session/client'
import type { BillingQuery } from '../schema'
import { billingReportSchema } from './schema'

export async function readBillingReport(base: string, query: BillingQuery, signal: AbortSignal) {
  const params = new URLSearchParams({ account: query.account, period: query.period, source: query.source })
  if (query.revision) params.set('revision', query.revision)
  const report = await request(base + '/billing/reports?' + params, { signal }, billingReportSchema)
  if (report.account !== query.account || report.period !== query.period || report.source !== query.source ||
      (query.revision && report.revision !== query.revision)) {
    throw new Error(translate('ui.the_billing_results_were_not_consistent_with_the_search_condition'))
  }
  return report
}
