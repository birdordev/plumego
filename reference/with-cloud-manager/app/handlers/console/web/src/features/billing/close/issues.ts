import { formatList } from '../../../shared/display/list'
import { translate } from '../../../shared/i18n/runtime'

const labels = new Map([
  ['account_not_approved', translate('ui.billing_close_account_not_approved')],
  ['account_not_eligible', translate('ui.billing_close_account_not_eligible')],
  ['provider_mismatch', translate('ui.billing_close_provider_mismatch')],
  ['current_report_missing', translate('ui.billing_close_current_report_missing')],
  ['current_revision_mismatch', translate('ui.billing_close_revision_mismatch')],
  ['report_superseded', translate('ui.billing_close_revision_mismatch')],
  ['report_digest_mismatch', translate('ui.billing_close_digest_mismatch')],
  ['archive_unverified', translate('ui.billing_close_archive_unverified')],
  ['currency_unapproved', translate('ui.billing_close_currency_unapproved')],
  ['currency_missing', translate('ui.billing_close_currency_missing')],
  ['billed_cost_mismatch', translate('ui.billing_close_billed_mismatch')],
  ['effective_cost_unavailable', translate('ui.billing_close_effective_unavailable')],
  ['effective_cost_mismatch', translate('ui.billing_close_effective_mismatch')],
  ['current_allocation_missing', translate('ui.billing_close_allocation_missing')],
  ['allocation_revision_mismatch', translate('ui.billing_close_allocation_revision_mismatch')],
  ['allocation_policy_mismatch', translate('ui.billing_close_allocation_policy_mismatch')],
  ['allocation_archive_unverified', translate('ui.billing_close_allocation_unverified')],
  ['allocation_coverage_unverified', translate('ui.billing_close_allocation_incomplete')],
  ['cost_center_missing', translate('ui.billing_close_cost_center_missing')],
  ['cost_center_unapproved', translate('ui.billing_close_cost_center_unapproved')],
])

export function issueText(issues: readonly string[]) {
  return formatList(issues.map((issue) => labels.get(issue) ?? translate('ui.billing_close_unknown_issue', issue)))
}
