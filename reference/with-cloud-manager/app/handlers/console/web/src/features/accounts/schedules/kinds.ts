import { translate } from '../../../shared/i18n/runtime'
const bucketSettingKinds: Record<string, string> = {
  'object-bucket-encryption': translate('ui.default_encryption_for_object_drums'),
  'object-bucket-versioning': translate('ui.object_barrel_version_control'),
}

const databaseObservationKinds: Record<string, string> = {
  'database-backups': translate('ui.database_backup'),
  'database-restore-windows': translate('ui.database_recovery_time'),
}

export const scheduleKinds = [
  'region', 'zone', 'instance', 'volume', 'snapshot', 'network', 'subnet', 'image', 'security-group', 'security-group-rule',
  'elastic-ip', 'load-balancer', 'dns-zone', 'object-bucket', ...Object.keys(bucketSettingKinds),
  'database-instance', ...Object.keys(databaseObservationKinds), 'cache-instance', 'kubernetes-cluster',
]

export function scheduleKindLabel(kind: string) {
  return bucketSettingKinds[kind] ?? databaseObservationKinds[kind] ?? kind
}

export function needsDatabaseTarget(kind: string) {
  return Object.hasOwn(databaseObservationKinds, kind)
}

export function hasGlobalScheduleScope(kind: string) {
  return kind === 'dns-zone' || kind === 'object-bucket' || Object.hasOwn(bucketSettingKinds, kind)
}

export function scheduleRegionLabel(region: string) {
  return region === 'global' || region === '' ? translate('ui.global') : region
}
