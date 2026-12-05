import { translate } from '@/shared/i18n/runtime'
export const freshnessStates = [
  ['fresh', translate('ui.immediately_completed')], ['stale', translate('ui.expired')], ['pending', translate('ui.no_complete_results_yet')],
] as const

export const freshnessStateLabels = new Map<string, string>(freshnessStates)

const siteKinds = new Map([
  ['bare-metal', translate('ui.naked_metal_servers')],
  ['kubernetes-cluster', translate('ui.kubernetes_cluster')],
  ['kubernetes-workload-policies', translate('kubernetes.workload_policies.schedule')],
  ['kubernetes-volume-snapshots', translate('kubernetes.volume_snapshots.title')],
  ['kubernetes-storage-classes', translate('kubernetes.storage_classes.title')],
  ['kubernetes-network-policies', translate('kubernetes.network_policies.schedule')],
  ['kubernetes-namespace-policies', translate('kubernetes.namespace_policies.schedule')],
  ['kubernetes-ingresses', translate('kubernetes.ingresses.schedule')],
  ['kubernetes-services', translate('kubernetes.services.schedule')],
  ['kubernetes-claims', translate('kubernetes.claims.schedule')],
  ['kubernetes-nodes', translate('kubernetes.nodes.schedule')],
  ['kubernetes-workloads', translate('ui.cluster_schedule_workload_snapshot')],
  ['kubernetes-workload-watch', translate('ui.cluster_schedule_workload_watch')],
])

export function sitePlanLabel(kind: string) {
  return siteKinds.get(kind) ?? kind
}
