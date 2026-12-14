import { translate } from '@/shared/i18n/runtime'

export const containerThresholdAlertRule = 'container_group_threshold'

export function containerThresholdGroupLabel(group: string) {
  if (group === '_all') return translate('container_threshold.all')
  if (group === '_standalone') return translate('container_threshold.standalone')
  return group
}
