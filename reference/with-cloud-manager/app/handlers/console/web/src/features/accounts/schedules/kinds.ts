import { supportsBucketPublicAccessBlock } from '@/shared/api/bucket-public-access-block'
import { translate } from '@/shared/i18n/runtime'

const idleScheduleKind = 'instance-idle'

const publicAccessBlockKind = 'object-bucket-public-access-block'

const bucketSettingKinds: Record<string, string> = {
  'object-bucket-encryption': translate('ui.default_encryption_for_object_drums'),
  'object-bucket-versioning': translate('ui.object_barrel_version_control'),
  'object-bucket-retention': translate('ui.bucket_retention_title'),
  'object-bucket-lifecycle': translate('ui.bucket_lifecycle_title'),
  'object-bucket-replication': translate('ui.bucket_replication_title'),
  'object-bucket-acl': translate('ui.bucket_acl_title'),
  [publicAccessBlockKind]: translate('ui.bucket_public_access_block_title'),
}

const databaseObservationKinds: Record<string, string> = {
  'database-backups': translate('ui.database_backup'),
  'database-restore-windows': translate('ui.database_recovery_time'),
}

const cacheBackupKind = 'cache-backups'
const siteNodesKind = 'kubernetes-nodes'
const siteClaimsKind = 'kubernetes-claims'
const siteServicesKind = 'kubernetes-services'
const siteIngressesKind = 'kubernetes-ingresses'
const sitePoliciesKind = 'kubernetes-namespace-policies'
const siteWorkloadPoliciesKind = 'kubernetes-workload-policies'
const siteVolumeSnapshotsKind = 'kubernetes-volume-snapshots'
const siteStorageClassesKind = 'kubernetes-storage-classes'
const siteNetworkPoliciesKind = 'kubernetes-network-policies'
const siteSnapshotKinds = [siteNodesKind, siteClaimsKind, siteServicesKind, siteIngressesKind, sitePoliciesKind, siteWorkloadPoliciesKind, siteNetworkPoliciesKind, siteStorageClassesKind, siteVolumeSnapshotsKind]

const clusterObservationKinds: Record<string, string> = {
  [siteWorkloadPoliciesKind]: translate('kubernetes.workload_policies.schedule'),
  [siteVolumeSnapshotsKind]: translate('kubernetes.volume_snapshots.title'),
  [siteStorageClassesKind]: translate('kubernetes.storage_classes.title'),
  [siteNetworkPoliciesKind]: translate('kubernetes.network_policies.schedule'),
  [sitePoliciesKind]: translate('kubernetes.namespace_policies.schedule'),
  [siteIngressesKind]: translate('kubernetes.ingresses.schedule'),
  [siteServicesKind]: translate('kubernetes.services.schedule'),
  [siteClaimsKind]: translate('kubernetes.claims.schedule'),
  [siteNodesKind]: translate('kubernetes.nodes.schedule'),
  'kubernetes-node-pools': translate('ui.cluster_schedule_node_pools'),
  'kubernetes-workloads': translate('ui.cluster_schedule_workload_snapshot'),
  'kubernetes-workload-watch': translate('ui.cluster_schedule_workload_watch'),
}

const scheduleKinds = [
  'region', 'zone', 'instance', 'volume', 'snapshot', 'network', 'subnet', 'image', 'security-group', 'security-group-rule',
  'elastic-ip', 'load-balancer', 'dns-zone', 'object-bucket', ...Object.keys(bucketSettingKinds),
  'database-instance', ...Object.keys(databaseObservationKinds), 'cache-instance', cacheBackupKind, 'kubernetes-cluster', ...Object.keys(clusterObservationKinds), idleScheduleKind,
]

export function scheduleKindsForProvider(provider: string) {
  if (provider === 'redfish') return ['bare-metal', 'region']
  if (provider === 'kubernetes-site') return ['kubernetes-cluster', ...siteSnapshotKinds, 'kubernetes-workloads', 'kubernetes-workload-watch']
  return scheduleKinds.filter((kind) =>
    !siteSnapshotKinds.includes(kind) && (kind !== publicAccessBlockKind || supportsBucketPublicAccessBlock(provider)),
  )
}

export function scheduleKindLabel(kind: string) {
  if (kind === 'bare-metal') return translate('ui.naked_metal_servers')
  if (kind === 'kubernetes-cluster') return translate('ui.kubernetes_cluster')
  if (kind === idleScheduleKind) return translate('ui.idle_instance_analysis')
  if (kind === cacheBackupKind) return translate('ui.cache_backups')
  return bucketSettingKinds[kind] ?? databaseObservationKinds[kind] ?? clusterObservationKinds[kind] ?? kind
}

export function scheduleTargetLabel(kind: string) {
  if (kind === idleScheduleKind) return translate('ui.schedule_instance_target_id')
  if (kind === cacheBackupKind) return translate('ui.cache_backup_instance_id')
  if (Object.hasOwn(databaseObservationKinds, kind)) return translate('ui.database_instance_id')
  if (Object.hasOwn(clusterObservationKinds, kind)) return translate('ui.cluster_schedule_target_id')
}

export function scheduleIntervalBounds(kind: string) {
  return kind === idleScheduleKind
    ? { min: 3600, max: 86400, initial: 86400 }
    : { min: 60, max: 604800, initial: 600 }
}

export function scheduleIntervalLabel(kind: string) {
  return kind === 'kubernetes-workload-watch'
    ? translate('ui.cluster_schedule_freshness_seconds')
    : translate('ui.inventory_interval_seconds')
}

export function hasGlobalScheduleScope(kind: string) {
  return kind === 'dns-zone' || kind === 'object-bucket' || Object.hasOwn(bucketSettingKinds, kind)
}

export function scheduleRegionLabel(region: string) {
  return region === 'global' || region === '' ? translate('ui.global') : region
}
