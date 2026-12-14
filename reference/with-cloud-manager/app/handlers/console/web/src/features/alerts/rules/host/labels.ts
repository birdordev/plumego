import { translate } from '@/shared/i18n/runtime'

export const hostThresholdMetrics = {
  cpu_milli: { name: translate('host_threshold.cpu'), max: 100_000_000, initial: 1000 },
  memory_mib: { name: translate('host_threshold.memory'), max: 8_589_934_591, initial: 1024 },
  filesystem_bp: { name: translate('host_threshold.filesystem'), max: 10_000, initial: 9000 },
  disk_io_bps: { name: translate('host_threshold.disk_io'), max: Number.MAX_SAFE_INTEGER, initial: 104_857_600 },
  network_drops_ps: { name: translate('host_threshold.network_drops'), max: Number.MAX_SAFE_INTEGER, initial: 10 },
  inode_bp: { name: translate('host_threshold.inode'), max: 10_000, initial: 9000 },
  swap_bp: { name: translate('host_threshold.swap'), max: 10_000, initial: 9000 },
}

export function isHostThresholdAlert(rule: string) {
  return rule === 'linux_host_threshold' || rule === 'linux_host_detail_threshold'
}
