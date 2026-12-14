import { translate } from '@/shared/i18n/runtime'

export const podNamespaceThresholdRule = 'kubernetes_pod_namespace_threshold'

export function podThresholdLabel(condition?: string) {
  if (condition === 'pending') return translate('pod_threshold.pending')
  if (condition === 'unhealthy') return translate('pod_threshold.unhealthy')
  return translate('pod_threshold.title')
}
