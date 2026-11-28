import { translate } from '../../../shared/i18n/runtime'
export const freshnessStates = [
  ['fresh', translate('ui.immediately_completed')], ['stale', translate('ui.expired')], ['pending', translate('ui.no_complete_results_yet')],
] as const

export const freshnessStateLabels = new Map<string, string>(freshnessStates)
