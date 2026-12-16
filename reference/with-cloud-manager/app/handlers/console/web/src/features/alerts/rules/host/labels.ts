import { translate } from '@/shared/i18n/runtime'
import { hostPressureMetrics } from '@/shared/display/host-pressure'

const hostThresholdMetrics = {
  cpu_milli: { name: translate('host_threshold.cpu'), max: 100_000_000, initial: 1000 },
  memory_mib: { name: translate('host_threshold.memory'), max: 8_589_934_591, initial: 1024 },
  filesystem_bp: { name: translate('host_threshold.filesystem'), max: 10_000, initial: 9000 },
  disk_io_bps: { name: translate('host_threshold.disk_io'), max: Number.MAX_SAFE_INTEGER, initial: 104_857_600 },
  disk_busy_bp: { name: translate('host_threshold.disk_busy'), max: 10_000, initial: 9000 },
  network_drops_ps: { name: translate('host_threshold.network_drops'), max: Number.MAX_SAFE_INTEGER, initial: 10 },
  network_errors_ps: { name: translate('host_threshold.network_errors'), max: Number.MAX_SAFE_INTEGER, initial: 10 },
  inode_bp: { name: translate('host_threshold.inode'), max: 10_000, initial: 9000 },
  service_restart_increase: { name: translate('host_threshold.service_restart_increase'), max: 0xffffffff, initial: 3 },
  swap_bp: { name: translate('host_threshold.swap'), max: 10_000, initial: 9000 },
}

export const pressureThresholdMetrics = hostPressureMetrics.map(({ threshold, name, entityName }) => ({
  metric: threshold, name: translate('host.named_metric', entityName, name), initial: 1000, max: 10_000,
  unit: translate('host_threshold.pressure_value'),
}))

export function basicHostThresholdDefinition(metric: keyof typeof hostThresholdMetrics) {
  return { ...hostThresholdMetrics[metric], unit: metric === 'service_restart_increase'
    ? translate('host_threshold.restart_increase_value') : translate('host_threshold.value') }
}

export function hostThresholdDefinition(metric: string) {
  if (Object.hasOwn(hostThresholdMetrics, metric)) {
    return basicHostThresholdDefinition(metric as keyof typeof hostThresholdMetrics)
  }
  return pressureThresholdMetrics.find((entry) => entry.metric === metric)
}

export function isHostThresholdAlert(rule: string) {
  return rule === 'linux_host_threshold' || rule === 'linux_host_detail_threshold' || rule === 'linux_host_pressure_threshold'
}
